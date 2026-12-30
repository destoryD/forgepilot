package runner

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"forgepilot/internal/agent"
)

var (
	ErrDockerUnavailable = errors.New("cannot read Docker daemon CPU count")
	ErrSandboxCPU        = errors.New("sandbox CPU limit exceeds Docker daemon capacity")
	ErrTestImage         = errors.New("cannot inspect local test images")
)

// DeploymentHint returns fixed text only. Docker diagnostics may contain
// environmental data, file names and parts of a private registry address.
func DeploymentHint(err error) string {
	switch {
	case errors.Is(err, ErrDockerUnavailable):
		return "check Docker socket path, permissions, daemon availability and FORGEPILOT_DOCKER_GID"
	case errors.Is(err, ErrSandboxCPU):
		return "sandbox.cpu exceeds Docker capacity. Set sandbox.cpu to 1 for a single CPU host"
	case errors.Is(err, ErrTestImage):
		return "check Docker access and pull every configured test_image on this host"
	case errors.Is(err, context.DeadlineExceeded):
		return "local Docker checks timed out, check daemon responsiveness"
	default:
		return ""
	}
}

// Accept one positive decimal integer, optionally followed by a line ending.
// Neither a failing CLI's diagnostics nor unbounded stdout belong in a probe.
type cpuOutput struct {
	buf [24]byte
	n   int
}

func (o *cpuOutput) Write(b []byte) (int, error) {
	n := copy(o.buf[o.n:], b)
	o.n += n
	if n != len(b) {
		return n, ErrDockerUnavailable
	}
	return n, nil
}

func (o *cpuOutput) count() (int, error) {
	text := string(o.buf[:o.n])
	if s, ok := strings.CutSuffix(text, "\n"); ok {
		text = strings.TrimSuffix(s, "\r")
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 || strconv.Itoa(n) != text {
		return 0, ErrDockerUnavailable
	}
	return n, nil
}

func checkDocker(ctx context.Context, sandbox agent.Sandbox, images []string) error {
	run := func(out io.Writer, failure error, args ...string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Stdout = out
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return failure
		}
		return nil
	}
	var output cpuOutput
	if err := run(&output, ErrDockerUnavailable, "info", "--format={{.NCPU}}"); err != nil {
		return err
	}
	cores, err := output.count()
	if err != nil {
		return err
	}
	// Test containers are siblings of the runner. The runner's own cgroup
	// limit and the number of worker slots do not determine this ceiling.
	if sandbox.EffectiveCPU() > float64(cores) {
		return ErrSandboxCPU
	}
	if len(images) == 0 {
		return ErrTestImage
	}
	args := append([]string{"image", "inspect", "--format={{.Id}}", "--"}, images...)
	return run(nil, ErrTestImage, args...)
}
