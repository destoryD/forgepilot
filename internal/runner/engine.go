package runner

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"forgepilot/internal/agent"
	"forgepilot/internal/jsoncheck"
)

// Sidecar selects how the standalone runner probes Docker. The control
// service and the zero value keep using the operator's Docker CLI context.
type Sidecar struct {
	Probe string
}

const engineSocket = "/var/run/docker.sock"

func (sidecar Sidecar) check(ctx context.Context, sandbox agent.Sandbox, images []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch sidecar.Probe {
	case "", "cli":
		return checkDocker(ctx, sandbox, images)
	case "engine":
		// Sandboxes still run through the CLI. Never probe a different
		// daemon than the one Compose has mounted for the CLI.
		if runtime.GOOS != "linux" || os.Getenv("DOCKER_HOST") != "unix://"+engineSocket {
			return ErrDockerUnavailable
		}
		for _, key := range []string{"DOCKER_CONTEXT", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION"} {
			if os.Getenv(key) != "" {
				return ErrDockerUnavailable
			}
		}
		if _, err := exec.LookPath("docker"); err != nil {
			return ErrDockerUnavailable
		}
		return checkEngine(ctx, engineSocket, sandbox, images)
	default:
		return ErrDockerUnavailable
	}
}

var (
	versionReply = jsoncheck.New("version", jsoncheck.Records{"version": {"ApiVersion": "", "MinAPIVersion": ""}})
	infoReply    = jsoncheck.New("info", jsoncheck.Records{"info": {"NCPU": ""}})
	imageReply   = jsoncheck.New("image", jsoncheck.Records{"image": {"Id": ""}})
	engineID     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func minorVersion(version string) (int, bool) {
	number, ok := strings.CutPrefix(version, "1.")
	v, err := strconv.Atoi(number)
	return v, ok && err == nil && v > 0 && strconv.Itoa(v) == number
}

// checkEngine makes only read-only requests over the local Unix socket. One
// transport is reused within this probe and closed before the next check.
// Keep failure categories local. Replies can contain private registry data.
func checkEngine(ctx context.Context, socket string, sandbox agent.Sandbox, images []string) error {
	var dial net.Dialer
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial.DialContext(ctx, "unix", socket)
		},
		DisableCompression:     true,
		MaxResponseHeaderBytes: 32 << 10,
	}
	defer transport.CloseIdleConnections()
	get := func(path string, schema *jsoncheck.Schema, dst any, unavailable error) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
		if err != nil {
			return unavailable
		}
		// RoundTrip never follows redirects and this transport has no proxy.
		res, err := transport.RoundTrip(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return unavailable
		}
		defer res.Body.Close()
		const limit = 2 << 20
		if res.StatusCode != http.StatusOK || res.ContentLength > limit {
			return unavailable
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || len(raw) > limit || !schema.Object(raw, 48) || json.Unmarshal(raw, dst) != nil {
			return unavailable
		}
		return ctx.Err()
	}
	var versions struct {
		ApiVersion    string
		MinAPIVersion string
	}
	if err := get("/version", versionReply, &versions, ErrDockerUnavailable); err != nil {
		return err
	}
	highest, ok := minorVersion(versions.ApiVersion)
	lowest, valid := minorVersion(versions.MinAPIVersion)
	// Support the schema shared by Engine API 1.40 through 1.48.
	version := min(highest, 48)
	if !ok || !valid || version < max(lowest, 40) {
		return ErrDockerUnavailable
	}
	prefix := "/v1." + strconv.Itoa(version)
	var info struct{ NCPU int }
	if err := get(prefix+"/info", infoReply, &info, ErrDockerUnavailable); err != nil {
		return err
	}
	if info.NCPU < 1 {
		return ErrDockerUnavailable
	}
	if sandbox.EffectiveCPU() > float64(info.NCPU) {
		return ErrSandboxCPU
	}
	if len(images) == 0 {
		return ErrTestImage
	}
	for _, image := range images {
		if agent.ValidateTest(image, []string{"true"}) != nil {
			return ErrTestImage
		}
		parts := strings.Split(image, "/")
		for i, part := range parts {
			if part == "" || part == "." || part == ".." {
				return ErrTestImage
			}
			parts[i] = url.PathEscape(part)
		}
		var local struct {
			ID string `json:"Id"`
		}
		if err := get(prefix+"/images/"+strings.Join(parts, "/")+"/json", imageReply, &local, ErrTestImage); err != nil {
			return err
		}
		if !engineID.MatchString(local.ID) {
			return ErrTestImage
		}
	}
	return ctx.Err()
}
