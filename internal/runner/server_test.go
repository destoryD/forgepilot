package runner

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

func fixture(image string) pilot.Config {
	c := pilot.Defaults()
	c.Mode, c.Workers = "live", 1
	c.Endpoint, c.Model, c.InputPrice, c.OutputPrice = "https://example.invalid", "fixture", 1, 1
	c.Repos = []pilot.Repo{{Name: "example/app", Base: "main", Paths: []string{"src/"}, Image: image, Command: []string{"sh", "check.sh"}}}
	return c
}

func TestServeStartupFailureReason(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	path := filepath.Join(dir, "private.sock")
	cfg := fixture("private-image:1")
	canceled, stop := context.WithCancel(t.Context())
	stop()
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	for _, tc := range []struct {
		ctx    context.Context
		want   error
		reason string
	}{
		{t.Context(), ErrDockerUnavailable, "daemon"},
		{canceled, context.Canceled, "canceled"},
		{expired, context.DeadlineExceeded, "timeout"},
	} {
		err := Serve(tc.ctx, path, cfg)
		if !errors.Is(err, tc.want) || ServiceFailureReason(err) != tc.reason {
			t.Errorf("expected %s, got %v", tc.reason, err)
		}
		wantReason(t, err, tc.reason)
	}
	cfg.Workers = 0
	if err := Serve(t.Context(), path, cfg); err == nil || ServiceFailureReason(err) != "unknown" {
		t.Fatal("invalid configuration reached Docker")
	}
	if ServiceFailureReason(errors.New("image")) != "unknown" {
		t.Fatal("inferred a reason from an unclassified error")
	}
}

// Allow the real HTTP client and handler to run in a test sandbox that
// disallows any socket operations. Linux transport is exercised separately.
type direct struct{ http.Handler }

func (t direct) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	t.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestClientAndHandler(t *testing.T) {
	c := fixture("sandbox:v1")
	c.Repos = append(c.Repos, pilot.Repo{Image: "other", Command: []string{"run"}})
	s := newService(c)
	cl := NewClient("unused")
	cl.http.Transport = direct{s}
	ctx := context.Background()
	s.check = func(context.Context) error { return errors.New("daemon not ready") }
	if cl.Ping(ctx) == nil {
		t.Error("unavailable daemon reported healthy")
	}
	s.check = func(context.Context) error { return nil }
	if err := cl.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	var calls int
	s.test = func(ctx context.Context, image string, argv []string, files map[string]string) (string, error) {
		calls++
		if image != "sandbox:v1" || len(argv) != 2 || files["check.sh"] != "source" {
			t.Error("unexpected execution")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("test command missing deadline")
		}
		if calls == 1 {
			return "success", nil
		}
		return "error\nBearer abcdef\npassword=12345\n\x1b[1mtrace", errors.New("internal error: never returned")
	}
	files := map[string]string{"check.sh": "source"}
	for _, tc := range []struct {
		image string
		cmd   []string
	}{
		{"sandbox:v1", []string{"run"}}, {"other", []string{"sh", "check.sh"}},
		{"sandbox:v1", []string{"sh", "check.sh", "extra"}},
	} {
		if _, err := cl.Test(ctx, tc.image, tc.cmd, files); err == nil {
			t.Error("accepted mismatched image and argv")
		}
	}
	if calls != 0 {
		t.Fatal("unexpected Docker execution")
	}
	call := func() (string, error) { return cl.Test(ctx, c.Repos[0].Image, c.Repos[0].Command, files) }
	if out, err := call(); err != nil || out != "success" {
		t.Fatal(out, err)
	}
	if out, err := call(); err == nil || err.Error() != "Docker test failed" || strings.Contains(out, "abcdef") || strings.Contains(out, "12345") || strings.Contains(out, "\x1b") || !strings.Contains(out, "trace") {
		t.Fatal(out, err)
	}
	s.slots <- struct{}{}
	if _, err := call(); err == nil || calls != 2 {
		t.Error("concurrency limit failed")
	}
	<-s.slots
	s.timeout = time.Millisecond
	s.test = func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if _, err := call(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
}

func TestRejectInvalidBodies(t *testing.T) {
	s := newService(fixture("ok"))
	s.test = func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("ran malformed input")
		return "", nil
	}
	const prefix = `{"image":"ok","command":["sh","check.sh"],"files":`
	for _, str := range []string{
		`{"files":{}}`, prefix + `{}}`, prefix + `{"../check.sh":"x"}}`, prefix + `{"a":null}}`,
		prefix + `{"a":"1","a":"2"}}`, prefix + `{"a":"1"},"image":"ok"}`,
		prefix + `{"a":"1"},"env":{"x":"y"}}`, prefix + `{"a":"1"}}{}`,
		prefix + `{"a":"` + strings.Repeat("a", 1<<20+1) + `"}}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/test", strings.NewReader(str))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("unexpected status: %d", w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/test", nil)
	req.ContentLength = maxRequest + 1
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Error(w.Code)
	}
}
