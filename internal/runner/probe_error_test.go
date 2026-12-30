package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func wantReason(t *testing.T, err error, want string) {
	t.Helper()
	var p interface{ RunnerReason() string }
	if !errors.As(err, &p) || p.RunnerReason() != want || err.Error() != "runner unavailable" {
		t.Errorf("wanted classified %q, got %v", want, err)
	}
}

func TestProbeReasonProtocol(t *testing.T) {
	s := newService(fixture("tests:v1"))
	c := NewClient("unused")
	c.http.Transport = direct{s}
	for cause, want := range map[error]string{
		ErrDockerUnavailable: "daemon", ErrSandboxCPU: "cpu", ErrTestImage: "image",
		context.DeadlineExceeded: "timeout", errors.New("docker path private"): "unknown",
	} {
		local := fmt.Errorf("private-error: %w", cause)
		s.check = func(context.Context) error { return local }
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != 503 || rec.Body.String() != "runner unavailable\n" || rec.Header().Get(reasonHeader) != want {
			t.Fatalf("unsafe health response %d %q %v", rec.Code, rec.Body, rec.Header())
		}
		wantReason(t, c.Ping(t.Context()), want)
	}
	s.check = func(context.Context) error { return nil }
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "ok\n" || len(rec.Header().Values(reasonHeader)) != 0 {
		t.Fatal("health response contains stale reason")
	}
}

func TestProbeUntrustedReply(t *testing.T) {
	c := NewClient("unused")
	for _, tc := range []struct {
		code   int
		values []string
	}{
		{503, nil}, {503, []string{"private-error"}}, {503, []string{"daemon", "cpu"}},
		{503, []string{"timeout, image"}}, {503, []string{"unreachable"}},
		{500, []string{"daemon"}}, {200, []string{"image"}},
	} {
		c.http.Transport = direct{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, v := range tc.values {
				w.Header().Add(reasonHeader, v)
			}
			http.Error(w, "private-registry", tc.code)
		})}
		wantReason(t, c.Ping(t.Context()), "unknown")
	}
}

type failedProbeTransport struct{}

func (failedProbeTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("private-socket-path")
}

func TestProbeTransportFailure(t *testing.T) {
	c := NewClient("unused")
	c.http.Transport = failedProbeTransport{}
	wantReason(t, c.Ping(t.Context()), "unreachable")
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	err := c.Ping(ctx)
	wantReason(t, err, "timeout")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if !errors.Is(c.Ping(ctx), context.Canceled) {
		t.Error("lost cancellation")
	}
}
