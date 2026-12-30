package runner

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

func waitForProbe(t *testing.T, s *service, waiters int) *probeCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.probe.mu.Lock()
		call := s.probe.active
		ready := call != nil && call.waiters == waiters
		s.probe.mu.Unlock()
		if ready {
			return call
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing shared check with %d waiters", waiters)
		}
		time.Sleep(time.Millisecond)
	}
}

func probeResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not finish promptly")
		return nil
	}
}

func startProbe(ctx context.Context, s *service) <-chan error {
	result := make(chan error, 1)
	go func() { result <- s.ready(ctx) }()
	return result
}

func TestReadinessSharesOnlyInflightChecks(t *testing.T) {
	cfg := fixture("local")
	cfg.Timeout = 3
	s := newService(cfg)
	client := NewClient("unused")
	client.http.Transport = direct{s}
	var checks atomic.Int32
	gate := make(chan struct{})
	s.check = func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 5*time.Second || checkTimeout >= pilot.RunnerProbeTimeout {
			t.Error("check must have a deadline inside the outer probe budget")
		}
		switch checks.Add(1) {
		case 1:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-gate:
				return nil
			}
		case 2:
			return errors.New("Docker unavailable")
		default:
			return nil
		}
	}
	const clients = 12
	results := make(chan error, clients)
	ctx := t.Context()
	for range clients {
		go func() { results <- client.Ping(ctx) }()
	}
	waitForProbe(t, s, clients)
	// Health traffic neither occupies a sandbox slot nor changes job limits.
	s.test = func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 2*time.Minute {
			t.Error("test inherited health deadline")
		}
		return "passed", nil
	}
	if _, err := client.Test(ctx, "local", cfg.Repos[0].Command, map[string]string{"check.sh": "source"}); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for range clients {
		if err := probeResult(t, results); err != nil {
			t.Fatal(err)
		}
	}
	if checks.Load() != 1 || client.Ping(ctx) == nil || client.Ping(ctx) != nil || checks.Load() != 3 {
		t.Fatal("shared results were duplicated or reused after completion")
	}
}

func TestReadinessIndependentCancellation(t *testing.T) {
	s := newService(fixture("local"))
	var checks atomic.Int32
	gate := make(chan struct{})
	s.check = func(ctx context.Context) error {
		checks.Add(1)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-gate:
			return nil
		}
	}
	leader, leave := context.WithCancel(t.Context())
	defer leave()
	first := startProbe(leader, s)
	call := waitForProbe(t, s, 1)
	follower, cancel := context.WithCancel(t.Context())
	defer cancel()
	second := startProbe(follower, s)
	third := startProbe(t.Context(), s)
	waitForProbe(t, s, 3)
	leave()
	cancel()
	if !errors.Is(probeResult(t, first), context.Canceled) || !errors.Is(probeResult(t, second), context.Canceled) {
		t.Fatal("a disconnected client kept waiting")
	}
	if waitForProbe(t, s, 1) != call {
		t.Fatal("lost the check with a remaining client")
	}
	close(gate)
	if err := probeResult(t, third); err != nil || checks.Load() != 1 {
		t.Fatal("disconnect cancelled another caller's check", err)
	}
}

func TestReadinessLastCancellationAndFreshStart(t *testing.T) {
	s := newService(fixture("local"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var checks atomic.Int32
	stopped, cleanup := make(chan struct{}), make(chan struct{})
	s.check = func(ctx context.Context) error {
		if checks.Add(1) == 1 {
			<-ctx.Done()
			close(stopped)
			select {
			case <-cleanup:
			case <-t.Context().Done():
			}
			return nil // a stale success after cancellation must not be reused
		}
		return errors.New("fresh check failed")
	}
	a, b := startProbe(ctx, s), startProbe(ctx, s)
	old := waitForProbe(t, s, 2)
	cancel()
	for _, result := range []<-chan error{a, b} {
		if !errors.Is(probeResult(t, result), context.Canceled) {
			t.Fatal("expected caller cancellation")
		}
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("abandoned check did not stop")
	}
	if err := s.ready(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("started work for an already cancelled caller")
	}
	short, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	if err := s.ready(short); !errors.Is(err, context.DeadlineExceeded) || checks.Load() != 1 {
		t.Fatal("started another check while the abandoned one was cleaning up", err)
	}
	next := startProbe(t.Context(), s)
	close(cleanup)
	err := probeResult(t, next)
	if err == nil || err.Error() != "fresh check failed" || checks.Load() != 2 {
		t.Fatal("new caller reused the abandoned check", err)
	}
	select {
	case <-old.done:
	default:
		t.Fatal("old worker still running")
	}
	s.probe.mu.Lock()
	defer s.probe.mu.Unlock()
	if s.probe.active != nil {
		t.Fatal("completed probe was retained")
	}
}

func TestReadinessShutdownReapsProbe(t *testing.T) {
	s := newService(fixture("local"))
	s.check = func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	}
	result := startProbe(t.Context(), s)
	call := waitForProbe(t, s, 1)
	s.probe.stop()
	select {
	case <-call.done:
	default:
		t.Fatal("probe was still running at shutdown")
	}
	if err := probeResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatal("shutdown exposed a late success", err)
	}
}

func TestReadinessPanicDoesNotStrandCallers(t *testing.T) {
	s := newService(fixture("local"))
	s.check = func(context.Context) error { panic("private image detail") }
	if err := s.ready(t.Context()); err == nil || err.Error() != "runner health check failed" {
		t.Fatal("check panic should fail closed without exposing details")
	}
	s.check = func(context.Context) error { return nil }
	if err := s.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
}
