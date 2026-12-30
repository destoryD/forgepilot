package pilot

import (
	"context"
	"time"

	"forgepilot/internal/observability"
)

// RunnerProbeTimeout leaves room for Unix socket transport and cleanup
// around the runner's five-second readiness check. Test jobs are separate.
const RunnerProbeTimeout = 8 * time.Second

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
	e.runnerProbe = probe
	e.runnerDown = probe != nil
}
func (e *Engine) Ready() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fault == nil && !e.runnerDown
}
func (e *Engine) checkRunner(ctx context.Context) {
	check, cancel := context.WithTimeout(ctx, RunnerProbeTimeout)
	defer cancel()
	err := e.runnerProbe(check)
	if err == nil {
		err = check.Err()
	}
	if ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runnerDown != (err != nil) {
		if err != nil {
			observability.Record(observability.RunnerUnavailable)
		} else {
			observability.Record(observability.RunnerReady)
		}
	}
	e.runnerDown = err != nil
}
