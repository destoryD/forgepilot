package pilot

import (
	"context"
	"errors"
	"time"

	"forgepilot/internal/observability"
)

// RunnerProbeTimeout leaves room for Unix socket transport and cleanup
// around the runner's five-second readiness check. Test jobs are separate.
const RunnerProbeTimeout = 8 * time.Second

// Probe observations belong to one installed check, never to the task
// volume. Replacing a probe also invalidates its outstanding observations.
type runnerProbe struct {
	check                       func(context.Context) error
	checked, changed            time.Time
	latencyMS                   int64
	checks, failed, consecutive int
	reason                      string
}

func runnerReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var classified interface{ RunnerReason() string }
	if errors.As(err, &classified) {
		switch code := classified.RunnerReason(); code {
		case "daemon", "cpu", "image", "timeout", "unreachable", "unknown":
			return code
		}
	}
	return "unknown"
}

// SetRunnerProbe installs a readiness gate before Run. A missing sidecar
// should not consume a job attempt or call the billed model provider.
func (e *Engine) SetRunnerProbe(probe func(context.Context) error) {
	e.setProbe(probe, false)
}

// SetLocalDockerProbe retains the direct Docker deployment mode in settings
// and metrics while applying the same dispatch gate as a remote runner.
func (e *Engine) SetLocalDockerProbe(probe func(context.Context) error) {
	e.setProbe(probe, true)
}

func (e *Engine) setProbe(probe func(context.Context) error, local bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.localProbe = local
	e.runnerProbe = nil
	if probe != nil {
		e.runnerProbe = &runnerProbe{check: probe}
	}
	e.runnerDown = probe != nil
}

func (e *Engine) readyLocked() bool { return e.fault == nil && !e.runnerDown }

func (e *Engine) Ready() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.readyLocked()
}

func (e *Engine) checkRunner(ctx context.Context) {
	e.mu.Lock()
	probe := e.runnerProbe
	e.mu.Unlock()
	if probe == nil || ctx.Err() != nil {
		return
	}
	check, cancel := context.WithTimeout(ctx, RunnerProbeTimeout)
	defer cancel()
	start := time.Now()
	err := probe.check(check)
	latency := time.Since(start).Milliseconds()
	if err == nil {
		err = check.Err()
	}
	reason := runnerReason(err)
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil || e.runnerProbe != probe {
		return
	}
	probe.checked, probe.latencyMS, probe.reason = now(), latency, reason
	if probe.checks == 0 || e.runnerDown != (err != nil) {
		probe.changed = probe.checked
	}
	probe.checks++
	if err != nil {
		probe.failed++
		probe.consecutive++
	} else {
		probe.consecutive = 0
	}
	if e.runnerDown != (err != nil) {
		if err != nil {
			observability.Record(observability.RunnerUnavailable)
		} else {
			observability.Record(observability.RunnerReady)
		}
	}
	e.runnerDown = err != nil
}
