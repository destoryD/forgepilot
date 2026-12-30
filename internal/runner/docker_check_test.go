package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// The test executable doubles as a Docker CLI in a private PATH. This also
// exercises process cancellation on hosts without a shell or a Docker engine.
func TestMain(m *testing.M) {
	if os.Getenv("FORGEPILOT_TEST_DOCKER_CLI") != "yes" || len(os.Args) < 2 ||
		strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") != "docker" {
		os.Exit(m.Run())
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	f.WriteString(strings.Join(os.Args[1:], "|") + "\n")
	f.Close()
	if os.Getenv("PROBE_WAIT") == os.Args[1] {
		time.Sleep(30 * time.Second)
	}
	if os.Args[1] == "info" {
		os.Stdout.WriteString(os.Getenv("PROBE_CPU"))
	}
	if os.Getenv("PROBE_FAIL") == os.Args[1] {
		os.Stderr.WriteString("private registry token and socket path")
		os.Exit(1)
	}
	os.Exit(0)
}

func TestDockerCPUOutput(t *testing.T) {
	for _, text := range []string{"", "0", "-1", "+1", "01", "1.0", "1e2", " 1", "1 ", "1\r", "1\n2", "1\n\n", "1\x00", "18446744073709551616", "warning\n2\n"} {
		var out cpuOutput
		out.Write([]byte(text))
		if _, err := out.count(); err != ErrDockerUnavailable {
			t.Errorf("accepted noncanonical CPU count %q", text)
		}
	}
	for _, text := range []string{"128", "128\n", "128\r\n"} {
		var out cpuOutput
		out.Write([]byte(text[:1]))
		out.Write([]byte(text[1:]))
		if n, err := out.count(); n != 128 || err != nil {
			t.Errorf("rejected CPU count %q: %d %v", text, n, err)
		}
	}
	var out cpuOutput
	if _, err := out.Write(make([]byte, 4096)); err != ErrDockerUnavailable {
		t.Fatal("unbounded CLI output")
	}
}

func TestCheckDocker(t *testing.T) {
	if (*agent.Sandbox)(nil).EffectiveCPU() != 2 {
		t.Fatal("omitting sandbox changed the legacy CPU limit")
	}
	dir := t.TempDir()
	name := "docker"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), cli, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FORGEPILOT_TEST_DOCKER_CLI", "yes")
	t.Setenv("PROBE_WAIT", "")
	images := []string{"local:1", "registry.example:5000/tests:v2"}
	const info = "info|--format={{.NCPU}}\n"
	const both = info + "image|inspect|--format={{.Id}}|--|local:1|registry.example:5000/tests:v2\n"
	log := filepath.Join(dir, "calls")
	for _, tc := range []struct {
		cpu                float64
		count, fail, calls string
		want               error
	}{
		{0, "2\n", "", both, nil},
		{0, "1\n", "", info, ErrSandboxCPU},
		{1, "1\n", "", both, nil},
		{1.0000000004, "1\n", "", both, nil},
		{1.0000000006, "1\n", "", info, ErrSandboxCPU},
		{0.5, "2\n", "image", both, ErrTestImage},
		{1, "2\n", "info", info, ErrDockerUnavailable},
		{1, "private diagnostic", "", info, ErrDockerUnavailable},
		{1, strings.Repeat("X", 256), "", info, ErrDockerUnavailable},
	} {
		t.Setenv("PROBE_CPU", tc.count)
		t.Setenv("PROBE_FAIL", tc.fail)
		if err := os.WriteFile(log, nil, 0600); err != nil {
			t.Fatal(err)
		}
		sandbox := agent.Sandbox{CPU: tc.cpu, Slots: 4}
		if got := checkDocker(t.Context(), sandbox, images); got != tc.want {
			t.Errorf("cpu %g daemon %q fail %q: got %v want %v", tc.cpu, tc.count, tc.fail, got, tc.want)
		}
		if raw, err := os.ReadFile(log); err != nil || string(raw) != tc.calls {
			t.Fatalf("unexpected commands %q want %q: %v", raw, tc.calls, err)
		}
	}
	t.Setenv("PROBE_CPU", "1\n")
	t.Setenv("PROBE_FAIL", "")
	if err := CheckDeployment(t.Context(), fixture("local:1")); !errors.Is(err, ErrSandboxCPU) || DeploymentHint(err) == "" {
		t.Fatalf("direct probe lost deployment hint: %v", err)
	} else {
		wantReason(t, err, "cpu")
	}
	t.Setenv("PROBE_CPU", "2\n")
	t.Setenv("PROBE_WAIT", "info")
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := checkDocker(stopped, agent.Sandbox{}, images); err != context.Canceled {
		t.Fatalf("canceled probe: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := checkDocker(ctx, agent.Sandbox{}, images); err != context.DeadlineExceeded || time.Since(start) > 5*time.Second {
		t.Fatalf("slow CLI did not stop on deadline: %v", err)
	}
}
