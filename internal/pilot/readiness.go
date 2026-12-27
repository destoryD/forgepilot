package pilot

import (
	"context"
	"log"
	"time"
)

// SetRunnerProbe installs a readiness gate before Run. A missing sidecar
// should not consume a job attempt or call the billed model provider.
func (e *Engine) SetRunnerProbe(probe func(context.Context) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runnerProbe = probe
	e.runnerDown = probe != nil
}
func (e *Engine) Ready() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fault == nil && !e.runnerDown
}
func (e *Engine) checkRunner(ctx context.Context) {
	check, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	err := e.runnerProbe(check)
	if ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runnerDown != (err != nil) {
		if err != nil {
			log.Printf("test runner unavailable, waiting to dispatch: %v", err)
		} else {
			log.Print("test runner ready")
		}
	}
	e.runnerDown = err != nil
}
