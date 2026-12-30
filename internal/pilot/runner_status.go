package pilot

import (
	"cmp"
	"time"

	"forgepilot/internal/agent"
)

// RunnerStatus exposes deployment limits, scheduler totals and the most
// recent completed check. It never carries image names or probe diagnostics.
type RunnerStatus struct {
	Mode                string    `json:"mode"`
	Kind                string    `json:"kind"`
	Status              string    `json:"status"`
	Ready               bool      `json:"ready"`
	Paused              bool      `json:"paused"`
	StorageFault        bool      `json:"storage_fault"`
	Workers             int       `json:"workers"`
	Active              int       `json:"active"`
	Queued              int       `json:"queued"`
	Held                int       `json:"held"`
	Testing             int       `json:"testing"`
	Slots               int       `json:"slots"`
	CPU                 float64   `json:"cpu"`
	MemoryMiB           int       `json:"memory_mib"`
	PIDs                int       `json:"pids"`
	RequiredImages      int       `json:"required_images"`
	CheckedAt           time.Time `json:"checked_at,omitzero"`
	ChangedAt           time.Time `json:"changed_at,omitzero"`
	StartedAt           time.Time `json:"started_at"`
	LatencyMS           *int64    `json:"latency_ms,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	Checks              int       `json:"checks"`
	FailedChecks        int       `json:"failed_checks"`
	Reason              string    `json:"reason,omitempty"`
}

// RunnerStatus is a local read. Probe progress never advances task cursors,
// and reading this endpoint cannot trigger a new check or a daily rollover.
func (e *Engine) RunnerStatus() RunnerStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := RunnerStatus{
		Mode: e.db.Mode, StartedAt: e.started,
		Ready: e.readyLocked(), Paused: e.db.Paused, StorageFault: e.fault != nil,
		Workers: e.cfg.Workers, Active: e.runningCount(),
	}
	for _, t := range e.db.Tasks {
		switch t.Status {
		case "queued":
			if t.Paused {
				out.Held++
			} else {
				out.Queued++
			}
		case "testing":
			out.Testing++
		}
	}
	if out.Mode == "demo" {
		out.Kind, out.Status = "demo", "demo"
		return out
	}

	// Both the direct Docker gate and sidecar size their slots once, before
	// saved worker overrides are applied. Images cover all deployed repos.
	var limits agent.Sandbox
	if e.defaults.Sandbox != nil {
		limits = *e.defaults.Sandbox
	}
	out.Slots = e.defaults.TestSlots()
	out.CPU = limits.EffectiveCPU()
	out.MemoryMiB, out.PIDs = cmp.Or(limits.MemoryMiB, 1024), cmp.Or(limits.PIDs, 256)
	images := make(map[string]struct{})
	for _, r := range e.defaults.Repos {
		images[r.Image] = struct{}{}
	}
	out.RequiredImages = len(images)
	out.Kind, out.Status = "local", "unconfigured"
	probe := e.runnerProbe
	if probe == nil {
		return out
	}
	if !e.localProbe {
		out.Kind = "sidecar"
	}
	if probe.checks == 0 {
		out.Status = "pending"
		return out
	}
	out.Status = "ready"
	if e.runnerDown {
		out.Status = "unavailable"
	}
	out.CheckedAt, out.ChangedAt = probe.checked, probe.changed
	ms := probe.latencyMS
	out.LatencyMS = &ms
	out.Checks, out.FailedChecks, out.ConsecutiveFailures = probe.checks, probe.failed, probe.consecutive
	out.Reason = probe.reason
	return out
}
