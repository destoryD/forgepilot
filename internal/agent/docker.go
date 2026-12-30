package agent

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const maxTestLog = 16 << 10

// ErrTestFailed distinguishes a command failure from an unavailable runner,
// sandbox setup error, timeout, or signal. Only the former can demonstrate
// that another model attempt failed in the same way.
var ErrTestFailed = errors.New("Docker test failed")

func testCommandExit(code int) bool {
	// 124 commonly denotes a deadline. Docker uses 125–127 for invocation
	// failures, and higher codes can represent signals or runtime failures.
	return code > 0 && code < 124
}

// Sandbox holds deployment limits only. A nil receiver or a zero field keeps
// the original default. Slots controls the runner, not individual containers.
type Sandbox struct {
	CPU          float64 `json:"cpu,omitempty"`
	MemoryMiB    int     `json:"memory_mib,omitempty"`
	PIDs         int     `json:"pids,omitempty"`
	WorkspaceMiB int     `json:"workspace_mib,omitempty"`
	TmpMiB       int     `json:"tmp_mib,omitempty"`
	Slots        int     `json:"slots,omitempty"`
}

func (s *Sandbox) Validate() error {
	if s == nil {
		return nil
	}
	if s.CPU != 0 && !(s.CPU >= 0.25 && s.CPU <= 16) {
		return fmt.Errorf("sandbox.cpu must be 0 or between 0.25 and 16")
	}
	for _, limit := range []struct {
		name             string
		value, low, high int
	}{
		{"memory_mib", s.MemoryMiB, 256, 32768},
		{"pids", s.PIDs, 32, 4096},
		{"workspace_mib", s.WorkspaceMiB, 32, 4096},
		{"tmp_mib", s.TmpMiB, 64, 16384},
		{"slots", s.Slots, 1, 64},
	} {
		if limit.value != 0 && (limit.value < limit.low || limit.value > limit.high) {
			return fmt.Errorf("sandbox.%s must be 0 or between %d and %d", limit.name, limit.low, limit.high)
		}
	}
	return nil
}

// EffectiveCPU uses Docker's nanocpu precision for both readiness and
// container creation. Existing deployments with no limit specified use two.
func (s *Sandbox) EffectiveCPU() float64 {
	if s == nil || s.CPU == 0 {
		return 2
	}
	return math.Round(s.CPU*1e9) / 1e9
}

// Work with local image names, registries with ports, tags or pinned digests.
var imageRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9./_:-]*(@sha256:[a-f0-9]{64})?$`)

func ValidateTest(image string, command []string) error {
	_, err := dockerArgs("validation", image, command)
	return err
}

func dockerArgs(name, image string, command []string) ([]string, error) {
	return (*Sandbox)(nil).dockerArgs(name, image, command)
}

func (s *Sandbox) dockerArgs(name, image string, command []string) ([]string, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s == nil {
		s = &Sandbox{}
	}
	if len(image) > 512 || !imageRef.MatchString(image) {
		return nil, fmt.Errorf("invalid Docker image")
	}
	if len(command) == 0 || len(command) > 128 || command[0] == "" || strings.HasPrefix(command[0], "-") {
		return nil, fmt.Errorf("invalid test command")
	}
	for _, arg := range command {
		if len(arg) > 4096 || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("invalid test argument")
		}
	}
	// Keep swap tied to memory and allow only numeric substitutions into
	// the fixed isolation flags.
	memory := "1g"
	if s.MemoryMiB != 0 {
		memory = fmt.Sprintf("%dm", s.MemoryMiB)
	}
	args := []string{
		"run", "--name", name, "--rm", "--pull=never", "--init", "-i",
		"--network=none", "--read-only", "--user=65534:65534", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", fmt.Sprintf("--pids-limit=%d", cmp.Or(s.PIDs, 256)), fmt.Sprintf("--cpus=%g", s.EffectiveCPU()),
		"--memory=" + memory, "--memory-swap=" + memory, "--log-driver=none",
		"--tmpfs", fmt.Sprintf("/workspace:rw,nosuid,nodev,exec,size=%dm,mode=1777", cmp.Or(s.WorkspaceMiB, 128)),
		"--tmpfs", fmt.Sprintf("/tmp:rw,nosuid,nodev,exec,size=%dm,mode=1777", cmp.Or(s.TmpMiB, 768)),
		"--env", "HOME=/tmp", "--env", "GOCACHE=/tmp/gocache", "--env", "GOTOOLCHAIN=local",
	}
	// Docker's client configuration can inject proxy credentials by default.
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		args = append(args, "--env", key+"=", "--env", strings.ToLower(key)+"=")
	}
	// No shell evaluation of repository data or of the operator's argv.
	args = append(args, "--entrypoint=/bin/sh", image, "-ec", `cd /workspace && tar -xf - || exit 125; exec "$@"`, "forgepilot")
	return append(args, command...), nil
}

// Stream only regular files, never a writable host mount or Docker socket.
func archive(files map[string]string) (io.Reader, error) {
	if len(files) == 0 || len(files) > 16000 {
		return nil, fmt.Errorf("invalid test archive file count")
	}
	names := make([]string, 0, len(files))
	size := 0
	for name, s := range files {
		if !safePath(name) {
			return nil, fmt.Errorf("unsafe test archive path")
		}
		size += len(s)
		if size > 24<<20 {
			return nil, fmt.Errorf("test archive exceeds 24 MiB")
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	for _, name := range names {
		content := files[name]
		if err := w.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(content)),
		}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, content); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &data, nil
}

type logTail []byte

func (b *logTail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= maxTestLog {
		*b = append((*b)[:0], p[n-maxTestLog:]...)
		return n, nil
	}
	if extra := len(*b) + n - maxTestLog; extra > 0 {
		*b = (*b)[:copy(*b, (*b)[extra:])]
	}
	*b = append(*b, p...)
	return n, nil
}

// Test runs an operator-configured argv inside a disposable Linux container.
// A local image containing /bin/sh, tar and project dependencies is required.
func Test(ctx context.Context, image string, command []string, files map[string]string) (string, error) {
	return (*Sandbox)(nil).Test(ctx, image, command, files)
}

// Test applies the deployment's limits to a single isolated test invocation.
func (s *Sandbox) Test(ctx context.Context, image string, command []string, files map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	name := "forgepilot-" + rand.Text()
	args, err := s.dockerArgs(name, image, command)
	if err != nil {
		return "", err
	}
	input, err := archive(files)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = input
	var buf logTail
	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	log := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, string(buf))
	if ctx.Err() != nil && cmd.Process != nil {
		// Killing the attached CLI alone can leave the container running.
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = exec.CommandContext(cleanup, "docker", "rm", "--force", name).Run()
		return log, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exit) && testCommandExit(exit.ExitCode()) {
			return log, fmt.Errorf("%w: %w", ErrTestFailed, err)
		}
		return log, fmt.Errorf("Docker test failed: %w", err)
	}
	return log, nil
}
