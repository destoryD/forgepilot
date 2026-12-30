//go:build linux

package runner

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

type engineReply struct {
	path   string
	status int
	body   string
}

// Serve only the scripted requests, in order, on a private Unix socket.
// If pause is set, stall part way through the final response body.
func fakeEngineSocket(t *testing.T, replies []engineReply, pause func()) string {
	t.Helper()
	socket := socketPath(t)
	dir := filepath.Dir(socket)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(dir, "missing.sock"))
	t.Setenv("HTTP_PROXY", "http://private-marker:password@127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(replies) || r.Method != http.MethodGet || r.URL.Path != replies[i].path ||
			r.URL.IsAbs() || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" ||
			r.Header.Get("X-Registry-Auth") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected Docker request #%d", i+1)
			http.Error(w, "private-marker", http.StatusBadRequest)
			return
		}
		reply := replies[i]
		w.Header().Set("Content-Type", "application/json")
		if reply.status >= 300 && reply.status < 400 {
			w.Header().Set("Location", "/private-marker")
		}
		w.WriteHeader(reply.status)
		if pause != nil && i == len(replies)-1 {
			_, _ = io.WriteString(w, "{")
			w.(http.Flusher).Flush()
			pause()
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
				t.Error("Docker response remained open after context cancellation")
			}
			return
		}
		_, _ = io.WriteString(w, reply.body)
	})}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
		if n := int(calls.Load()); n != len(replies) {
			t.Errorf("received %d Docker requests, want %d", n, len(replies))
		}
	})
	return socket
}

const engineTestImage = "private-marker.local:5000/team/tools/test:1.2"

func engineScript(version, minimum, chosen string, images []string) []engineReply {
	prefix := "/v" + chosen
	script := []engineReply{
		{"/version", 200, `{"Version":"private-marker","ApiVersion":"` + version + `","MinAPIVersion":"` + minimum + `"}`},
		{prefix + "/info", 200, `{"NCPU":2,"ID":"private-marker","Name":"private-marker"}`},
	}
	for _, image := range images {
		script = append(script, engineReply{prefix + "/images/" + image + "/json", 200,
			`{"Id":"sha256:` + strings.Repeat("0a", 32) + `","Config":{"Labels":{"k":"v","K":"w"}},"Comment":"private-marker"}`})
	}
	return script
}

func TestCheckEngineVersions(t *testing.T) {
	images := []string{engineTestImage, "private-marker.local:5000/group/cache@sha256:" + strings.Repeat("ab", 32)}
	for _, tc := range []struct{ version, minimum, chosen string }{
		{"1.55", "1.40", "1.48"},
		{"1.48", "1.48", "1.48"},
		{"1.47", "1.40", "1.47"},
		{"1.40", "1.24", "1.40"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			socket := fakeEngineSocket(t, engineScript(tc.version, tc.minimum, tc.chosen, images), nil)
			if err := checkEngine(t.Context(), socket, agent.Sandbox{CPU: 2}, images); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func assertEngineFailure(t *testing.T, socket string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("expected %v, got %T", want, got)
	}
	for _, text := range []string{got.Error(), DeploymentHint(got)} {
		if strings.Contains(text, "private-marker") || strings.Contains(text, filepath.Dir(socket)) {
			t.Fatal("Docker diagnostics exposed private data")
		}
	}
}

func TestCheckEngineFailures(t *testing.T) {
	images := []string{engineTestImage, "unused:2"}
	base := engineScript("1.48", "1.40", "1.48", images)
	const denied = `{"message":"private-marker"}`
	for _, tc := range []struct {
		name   string
		stage  int
		status int
		body   string
		want   error
	}{
		{"forbidden", 0, 403, denied, ErrDockerUnavailable},
		{"redirect", 0, 302, base[0].body, ErrDockerUnavailable},
		{"old", 0, 200, `{"ApiVersion":"1.39","MinAPIVersion":"1.24"}`, ErrDockerUnavailable},
		{"new", 0, 200, `{"ApiVersion":"1.55","MinAPIVersion":"1.49"}`, ErrDockerUnavailable},
		{"reversed", 0, 200, `{"ApiVersion":"1.41","MinAPIVersion":"1.44"}`, ErrDockerUnavailable},
		{"noMin", 0, 200, `{"ApiVersion":"1.48"}`, ErrDockerUnavailable},
		{"noMax", 0, 200, `{"MinAPIVersion":"1.40"}`, ErrDockerUnavailable},
		{"malformed", 0, 200, `{"ApiVersion":"1.48/private-marker","MinAPIVersion":"1.40"}`, ErrDockerUnavailable},
		{"oversize", 0, 200, base[0].body + strings.Repeat(" ", 2<<20), ErrDockerUnavailable},
		{"unauthorized", 1, 401, denied, ErrDockerUnavailable},
		{"noCPU", 1, 200, `{}`, ErrDockerUnavailable},
		{"zero", 1, 200, `{"NCPU":0}`, ErrDockerUnavailable},
		{"duplicate", 1, 200, `{"NCPU":1,"NCPU":2}`, ErrDockerUnavailable},
		{"alias", 1, 200, `{"ncpu":1,"NCPU":2}`, ErrDockerUnavailable},
		{"negative", 1, 200, `{"NCPU":-1}`, ErrDockerUnavailable},
		{"fraction", 1, 200, `{"NCPU":2.5}`, ErrDockerUnavailable},
		{"string", 1, 200, `{"NCPU":"2"}`, ErrDockerUnavailable},
		{"trailing", 1, 200, base[1].body + denied, ErrDockerUnavailable},
		{"capacity", 1, 200, `{"NCPU":1}`, ErrSandboxCPU},
		{"imageDenied", 2, 403, denied, ErrTestImage},
		{"imageRedirect", 2, 307, base[2].body, ErrTestImage},
		{"missing", 2, 404, denied, ErrTestImage},
		{"noID", 2, 200, `{}`, ErrTestImage},
		{"truncated", 2, 200, `{"Id":`, ErrTestImage},
		{"short", 2, 200, `{"Id":"sha256:` + strings.Repeat("a", 63) + `"}`, ErrTestImage},
		{"upper", 2, 200, `{"Id":"sha256:` + strings.Repeat("A", 64) + `"}`, ErrTestImage},
		{"noPrefix", 2, 200, `{"Id":"` + strings.Repeat("0", 64) + `"}`, ErrTestImage},
		{"second", 3, 500, denied, ErrTestImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := append([]engineReply(nil), base[:tc.stage+1]...)
			script[tc.stage].status, script[tc.stage].body = tc.status, tc.body
			socket := fakeEngineSocket(t, script, nil)
			err := checkEngine(t.Context(), socket, agent.Sandbox{CPU: 2}, images)
			assertEngineFailure(t, socket, err, tc.want)
		})
	}
	t.Run("noSocket", func(t *testing.T) {
		socket := socketPath(t)
		err := checkEngine(t.Context(), socket, agent.Sandbox{}, images)
		assertEngineFailure(t, socket, err, ErrDockerUnavailable)
	})
}

func TestCheckEngineCancel(t *testing.T) {
	images := []string{engineTestImage, "unused:2"}
	base := engineScript("1.48", "1.40", "1.48", images)
	t.Run("before", func(t *testing.T) {
		socket := fakeEngineSocket(t, nil, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		assertEngineFailure(t, socket, checkEngine(ctx, socket, agent.Sandbox{}, images), context.Canceled)
	})
	t.Run("image", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		socket := fakeEngineSocket(t, base[:3], cancel)
		assertEngineFailure(t, socket, checkEngine(ctx, socket, agent.Sandbox{}, images), context.Canceled)
	})
	t.Run("timeout", func(t *testing.T) {
		socket := fakeEngineSocket(t, base[:2], func() {})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		assertEngineFailure(t, socket, checkEngine(ctx, socket, agent.Sandbox{}, images), context.DeadlineExceeded)
	})
}

func TestCheckEngineGuards(t *testing.T) {
	t.Run("imagePath", func(t *testing.T) {
		for _, name := range []string{"a/../other", "repo//alpine", "tags/./x", "repo?extra", "bad#name", "a%2fb"} {
			socket := fakeEngineSocket(t, engineScript("1.48", "1.40", "1.48", nil), nil)
			assertEngineFailure(t, socket, checkEngine(t.Context(), socket, agent.Sandbox{}, []string{name}), ErrTestImage)
		}
	})
	t.Run("noCLI", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "unix://"+engineSocket)
		t.Setenv("PATH", t.TempDir())
		for _, mode := range []string{"engine", "invalid"} {
			check := Sidecar{Probe: mode}.service(fixture("private-marker:1")).check
			if err := check(t.Context()); err != ErrDockerUnavailable {
				t.Fatal("missing required CLI or invalid probe accepted")
			}
		}
	})
}

func TestCheckEngineDocker(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if image == "" {
		t.Skip("requires an explicitly configured local Linux Docker fixture")
	}
	const localHost = "unix://" + engineSocket
	if host := os.Getenv("DOCKER_HOST"); host != "" && host != localHost || os.Getenv("DOCKER_CONTEXT") != "" {
		t.Skip("requires Docker's default local Unix socket")
	}
	// A default Linux install leaves DOCKER_HOST unset. Explicitly pin
	// both probes to the same local daemon, just like the Compose runner.
	t.Setenv("DOCKER_HOST", localHost)
	cfg := fixture(image)
	cfg.Sandbox = &agent.Sandbox{CPU: 1}
	for _, probe := range []string{"cli", "engine"} {
		svc := Sidecar{Probe: probe}.service(cfg)
		start := time.Now()
		if err := svc.ready(t.Context()); err != nil {
			t.Fatalf("%s fixture failed: %v", probe, err)
		}
		t.Logf("%s readiness %v", probe, time.Since(start))
	}
	ctx, cancel := context.WithTimeout(t.Context(), checkTimeout)
	defer cancel()
	if err := checkEngine(ctx, engineSocket, *cfg.Sandbox, []string{image, "forgepilot-unavailable:offline-test"}); err != ErrTestImage {
		t.Fatal("missing local image did not block readiness")
	}
}
