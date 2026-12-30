package runner

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Exercise real five-second startup probes without Docker. exec replaces the
// shell so its PID remains the CLI's PID when CommandContext kills it.
func TestServeStartupLinux(t *testing.T) {
	const cli = `#!/bin/sh
set -eu
cd "$PROBE_DIR"
if [ -f pid ]; then
    read -r prior < pid
    if kill -0 "$prior" 2>/dev/null; then echo overlap >> calls; exit 1; fi
fi
echo "$$" > pid
echo "$*" >> calls
if [ -S run/r.sock ]; then echo early >> calls; exit 1; fi
echo private-diagnostic >&2
case "$PROBE_MODE:$1" in
    timeout:info|cancel:info|single:info) : > waiting; exec /bin/sleep 30 ;;
    recover:image)
        if [ ! -f waiting ]; then : > waiting; exec /bin/sleep 30; fi ;;
    daemon:info|image:image) exit 1 ;;
    cpu:info) echo 1 ;;
    *:info) echo 2 ;;
    *:image) exit 0 ;;
    *) exit 1 ;;
esac
`
	const info = "info --format={{.NCPU}}\n"
	const both = info + "image inspect --format={{.Id}} -- local:1\n"
	for _, tc := range []struct {
		mode, calls, reason string
		cause               error
	}{
		{"recover", both + both, "", nil},
		{"timeout", info + info, "timeout", context.DeadlineExceeded},
		{"cancel", info, "canceled", context.Canceled},
		{"daemon", info, "daemon", ErrDockerUnavailable},
		{"cpu", info, "cpu", ErrSandboxCPU},
		{"image", both, "image", ErrTestImage},
		{"listen", both, "listen", nil},
		{"single", info, "timeout", context.DeadlineExceeded}, // CheckDeployment
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "run", "r.sock")
			t.Setenv("PROBE_MODE", tc.mode)
			t.Setenv("PROBE_DIR", dir)
			t.Setenv("PATH", dir)
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(cli), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.mode == "listen" {
				// An invalid socket directory must fail without logging its path.
				if err := os.WriteFile(filepath.Dir(path), []byte("private"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			finished := make(chan struct{})
			var result error
			go func() {
				defer close(finished)
				cfg := fixture("local:1")
				if tc.mode == "single" {
					result = CheckDeployment(ctx, cfg)
				} else {
					result = Serve(ctx, path, cfg)
				}
			}()
			defer func() { cancel(); <-finished }()
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			deadline := time.NewTimer(25 * time.Second)
			defer deadline.Stop()
			listened := false
		wait:
			for {
				select {
				case <-finished:
					break wait
				case <-deadline.C:
					t.Fatal("startup did not terminate")
				case <-tick.C:
					if tc.mode == "cancel" {
						if _, err := os.Stat(filepath.Join(dir, "waiting")); err == nil {
							cancel()
						}
					}
					if _, err := os.Stat(path); err == nil && !listened {
						if tc.mode != "recover" {
							t.Fatal("socket appeared before successful preflight")
						}
						conn, err := net.DialTimeout("unix", path, time.Second)
						if errors.Is(err, syscall.ECONNREFUSED) {
							// bind creates the path just before listen enables connections.
							continue
						}
						if err != nil {
							t.Fatal(err)
						}
						conn.Close()
						listened = true
						cancel()
					}
				}
			}
			if tc.mode == "recover" {
				if !listened || result != nil {
					t.Fatalf("did not serve after recovery: %v", result)
				}
			} else {
				wantReason(t, result, tc.reason)
				if ServiceFailureReason(result) != tc.reason || tc.cause != nil && !errors.Is(result, tc.cause) {
					t.Fatal("wrong startup failure", result)
				}
				if _, err := os.Stat(filepath.Dir(path)); tc.mode != "listen" && !os.IsNotExist(err) {
					t.Fatal("touched socket directory on preflight failure")
				}
			}
			if _, err := os.Lstat(path); err == nil {
				t.Fatal("socket remained after shutdown")
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || string(calls) != tc.calls {
				t.Fatalf("unexpected CLI calls: %q (%v)", calls, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "pid"))
			pid, parse := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || parse != nil || pid <= 0 || syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Fatal("CLI did not exit and get reaped")
			}
		})
	}
}
