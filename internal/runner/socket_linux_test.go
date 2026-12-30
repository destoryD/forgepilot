//go:build linux

package runner

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func socketPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "private", "r.sock")
}

func TestPrivateSocket(t *testing.T) {
	path := socketPath(t)
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(path); err == nil {
		t.Fatal("overwrote a regular file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal("modified non-socket path")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(path); err == nil {
		t.Fatal("accepted unsafe directory mode")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}

	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	if _, _, err = listen(path); err == nil {
		t.Fatal("replaced active socket")
	}
	old.Close()
	_, release, err := listen(path)
	if err != nil {
		t.Fatal("failed to reclaim stale socket", err)
	}
	defer release()
	if f, err := os.Lstat(path); err != nil || f.Mode().Perm() != 0600 || f.Mode()&os.ModeSocket == 0 {
		t.Fatal("socket not private")
	}
	if _, _, err = listen(path); err == nil {
		t.Fatal("second runner acquired directory")
	}
}

func TestSocketCancellation(t *testing.T) {
	path := socketPath(t)
	l, release, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	s := newService(fixture("test"))
	started, stopped := make(chan struct{}), make(chan struct{})
	s.test = func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return "", ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := make(chan error, 1)
	go func() { server <- s.serve(ctx, l) }()
	req, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	result := make(chan error, 1)
	go func() {
		_, err := NewClient(path).Test(req, "test", []string{"sh", "check.sh"}, map[string]string{"check.sh": "sleep 10"})
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("worker not started")
	}
	cancelRequest()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("unexpected cancellation", err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("client disconnect did not cancel worker")
	}
	cancel()
	if err = <-server; err != nil {
		t.Fatal(err)
	}
}

func TestRunnerDocker(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if image == "" {
		t.Skip("requires a local Linux Alpine image")
	}
	cfg := fixture(image)
	cfg.Sandbox = &agent.Sandbox{CPU: 1}
	path := socketPath(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, path, cfg) }()
	c := NewClient(path)
	for c.Ping(ctx) != nil {
		select {
		case err := <-done:
			t.Fatal("runner failed to start", err)
		case <-ctx.Done():
			t.Fatal("runner unavailable")
		case <-time.After(50 * time.Millisecond):
		}
	}
	argv := cfg.Repos[0].Command
	for _, tc := range []struct {
		src  string
		pass bool
	}{
		{`test "$(id -u)" = 65534 && test ! -e /var/run/docker.sock && echo verified`, true},
		{`echo failed; exit 3`, false},
	} {
		out, err := c.Test(ctx, image, argv, map[string]string{"check.sh": tc.src})
		if tc.pass != (err == nil) || tc.pass != strings.Contains(out, "verified") || (!tc.pass && !strings.Contains(out, "failed")) {
			t.Fatalf("unexpected result: %s %v", out, err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket left after shutdown")
	}
}
