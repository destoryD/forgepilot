package pilot

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/observability"
)

type cooldownClient interface {
	SetRateLimitWindow(time.Time, func(time.Time))
	RateLimit() error
}

// A GitHub response may arrive while the caller holds Engine.mu. Keep the
// deadline outside the task transaction and never call back into the engine.
// The live directory lock covers the lifetime of this observer.
type githubCooldown struct {
	mu     sync.Mutex
	client cooldownClient
	path   string
	saved  time.Time
	closed bool
}

func (e *Engine) attachGitHubCooldown() {
	client, ok := e.forge.(cooldownClient)
	if !ok || e.cfg.Mode != "live" {
		return
	}
	s := &githubCooldown{client: client, path: filepath.Join(e.cfg.Data, "live.github-cooldown")}
	until, err := readGitHubCooldown(s.path)
	if err != nil {
		observability.Record(observability.GitHubCooldownFailed)
	} else if until.After(now()) {
		s.saved = until
	}
	e.githubCooldown = s
	client.SetRateLimitWindow(s.saved, s.record)
	// A reused client can already have a later deadline than this volume.
	s.record(s.current())
}

func (s *githubCooldown) current() time.Time {
	var limit *forge.RateLimitError
	if errors.As(s.client.RateLimit(), &limit) && limit != nil {
		return limit.RetryAt
	}
	return time.Time{}
}

var errMalformedCooldown = errors.New("invalid GitHub cooldown")

func readGitHubCooldown(path string) (time.Time, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	const maxBytes = 64
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return time.Time{}, errMalformedCooldown
	}
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return time.Time{}, err
	}
	var raw string
	if len(b) > maxBytes || json.Unmarshal(b, &raw) != nil {
		return time.Time{}, errMalformedCooldown
	}
	until, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || until.UTC().Format(time.RFC3339Nano) != raw {
		return time.Time{}, errMalformedCooldown
	}
	return until.UTC(), nil
}

func (s *githubCooldown) record(until time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.saveLocked(until)
	}
}

func (s *githubCooldown) saveLocked(until time.Time) {
	until = until.UTC()
	if !until.After(s.saved) || !until.After(now()) {
		return
	}
	// Never change the GitHub request outcome on a metadata write error.
	if until.Year() > 9999 || replace(s.path, until) != nil {
		observability.Record(observability.GitHubCooldownFailed)
		return
	}
	s.saved = until
}

func (s *githubCooldown) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		s.client.SetRateLimitWindow(time.Time{}, nil)
		// With requests drained, give an earlier failed write one last
		// chance before releasing this volume. A saved window is a no-op.
		s.saveLocked(s.current())
	}
}
