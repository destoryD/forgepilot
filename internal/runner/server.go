package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"forgepilot/internal/agent"
	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
)

type service struct {
	repos   []pilot.Repo
	slots   chan struct{}
	probe   healthProbe
	timeout time.Duration
	check   func(context.Context) error
	test    pilot.Tester
}

func newService(c pilot.Config) *service {
	return Sidecar{}.service(c)
}

func (sidecar Sidecar) service(c pilot.Config) *service {
	var images []string
	for _, r := range c.Repos {
		if !slices.Contains(images, r.Image) {
			images = append(images, r.Image)
		}
	}
	// Snapshot the deployment once. Test requests cannot override these limits.
	var sandbox agent.Sandbox
	if c.Sandbox != nil {
		sandbox = *c.Sandbox
	}
	slots := c.TestSlots()
	return &service{repos: c.Repos, slots: make(chan struct{}, slots),
		timeout: min(time.Duration(c.Timeout)*time.Minute, 15*time.Minute), test: sandbox.Test,
		check: func(ctx context.Context) error { return sidecar.check(ctx, sandbox, images) },
	}
}

// CheckDeployment runs the same read-only Docker checks as Serve, without
// creating a socket, launching a sandbox or reading application secrets.
func CheckDeployment(ctx context.Context, c pilot.Config) error {
	if c.Mode != "live" {
		return errors.New("runner requires live configuration")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	s := newService(c)
	defer s.probe.stop()
	if err := s.ready(ctx); err != nil {
		return &probeError{dockerReason(err), err}
	}
	return nil
}

// Serve binds a Unix socket only. The caller supplies the exact same
// read-only operator configuration as the web service, without its keys.
func Serve(ctx context.Context, path string, c pilot.Config) error {
	return Sidecar{}.Serve(ctx, path, c)
}

func (sidecar Sidecar) Serve(ctx context.Context, path string, c pilot.Config) error {
	if c.Mode != "live" {
		return errors.New("runner requires live configuration")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	s := sidecar.service(c)
	defer s.probe.stop()
	// Before binding there are no health clients to share a probe. Each
	// startup attempt must finish before we can repeat the entire check.
	if err := doctorChecks(ctx, checkTimeout, s.check); err != nil {
		if errors.Is(err, context.Canceled) {
			return &probeError{"canceled", err}
		}
		return &probeError{dockerReason(err), err}
	}
	l, release, err := listen(path)
	if err != nil {
		return &probeError{"listen", err}
	}
	defer release()
	return s.serve(ctx, l)
}

// ServiceFailureReason exposes only categories assigned locally by Serve.
// In particular, do not derive a reason from Docker output or a socket path.
func ServiceFailureReason(err error) string {
	var failure *probeError
	if errors.As(err, &failure) {
		return failure.reason
	}
	return "unknown"
}

func (s *service) serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	logger := observability.Current()
	srv := &http.Server{
		Handler: logger.Runner(s), ErrorLog: logger.HTTPErrorLog(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: s.timeout + time.Minute, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	srv.SetKeepAlivesEnabled(false)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	observability.Record(observability.Starting)
	var result error
	select {
	case result = <-done:
		cancel()
	case <-ctx.Done():
	}
	// BaseContext cancellation reaches agent.Test before Shutdown waits for
	// its bounded Docker cleanup. Do not leave compute running on shutdown.
	deadline, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	if err := srv.Shutdown(deadline); err != nil {
		_ = srv.Close()
		return err
	}
	if errors.Is(result, http.ErrServerClosed) {
		return nil
	}
	return result
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		if err := s.ready(r.Context()); err != nil {
			w.Header().Set(reasonHeader, dockerReason(err))
			http.Error(w, "runner unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/v1/test" {
		http.NotFound(w, r)
		return
	}
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > maxRequest {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		http.Error(w, "runner busy", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	j, err := parseJob(r.Body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "invalid job", http.StatusBadRequest)
		}
		return
	}
	// Match the complete pair against a single repo. Execute only the trusted
	// config values, never strings taken directly from the request.
	for _, repo := range s.repos {
		if repo.Image != j.Image || !slices.Equal(repo.Command, j.Command) {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		out, err := s.test(ctx, repo.Image, repo.Command, j.Files)
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			http.Error(w, "test cancelled or timed out", http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_ = json.NewEncoder(w).Encode(verdict{Passed: err == nil, Output: feedback(out), CommandFailed: errors.Is(err, agent.ErrTestFailed)})
		return
	}
	http.Error(w, "unlisted image or command", http.StatusForbidden)
}

var redaction = regexp.MustCompile(`(?i)(?:gh[opsur]_|github_pat_|sk-)[a-z0-9_-]{12,}|(?:bearer|token|password|api[_-]?key|secret)[\s:="']+[^\s"']+|https?://[^\s/]+@|\x1b\[[0-9;]*[a-z]`)

func feedback(s string) string {
	if strings.Contains(s, "PRIVATE KEY-----") {
		return "[sensitive output removed]"
	}
	s = redaction.ReplaceAllString(s, "[redacted]")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)
}
