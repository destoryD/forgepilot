package web

import (
	"fmt"
	"maps"
	"net/http"
	"runtime"
	rt "runtime/metrics"
	"slices"
	"strings"

	"forgepilot/internal/pilot"
)

// Expose text format 0.0.4 behind the same authentication as other API reads.
// Snapshot-based values are gauges: history can be restored, pruned or retried.
func metrics(e *pilot.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		m := e.Metrics()
		var b strings.Builder
		b.Grow(4096)
		describe := func(name, help, kind string) {
			fmt.Fprintf(&b, "# HELP forgepilot_%s %s\n# TYPE forgepilot_%s %s\n", name, help, name, kind)
		}
		gauge := func(name, help string, value any) {
			describe(name, help, "gauge")
			fmt.Fprintf(&b, "forgepilot_%s %v\n", name, value)
		}
		counter := func(name, help string, value any) {
			describe(name, help, "counter")
			fmt.Fprintf(&b, "forgepilot_%s %v\n", name, value)
		}
		flag := func(name, help string, state bool) {
			value := 0
			if state {
				value = 1
			}
			gauge(name, help, value)
		}
		flag("ready", "Storage and any configured runner are ready.", m.Ready)
		flag("demo", "Offline demonstration mode.", m.Demo)
		flag("paused", "Scheduling is paused.", m.Paused)
		flag("storage_fault", "A state write failed.", m.StorageFault)
		flag("runner_configured", "Independent runner probe is configured.", m.RunnerConfigured)
		flag("runner_unavailable", "Independent runner or local Docker has no current successful probe.", m.RunnerDown)
		// An unobserved runner has no measured duration or transition time.
		if m.RunnerChecks > 0 {
			counter("runner_checks_total", "Completed readiness checks by the current runner probe.", m.RunnerChecks)
			counter("runner_failed_checks_total", "Failed readiness checks by the current runner probe.", m.RunnerFailedChecks)
			gauge("runner_consecutive_failures", "Consecutive failed runner checks since the last success.", m.RunnerConsecutiveFailures)
			gauge("runner_last_check_timestamp_seconds", "Unix time of the last completed runner check.", m.RunnerLastCheckSeconds)
			gauge("runner_last_check_duration_seconds", "Duration of the last completed runner check in seconds.", m.RunnerLastCheckDurationSeconds)
			gauge("runner_last_change_timestamp_seconds", "Unix time of the first runner observation or latest readiness transition.", m.RunnerLastChangeSeconds)
		}
		gauge("github_cooldown_seconds", "Seconds remaining in the shared GitHub API cooldown.", m.GitHubCooldownSeconds)
		gauge("workers", "Configured concurrent task limit.", m.Workers)
		gauge("workers_active", "Slots claimed by tasks and goal planning.", m.Active)
		gauge("goal_plans_interrupted", "Retained goal planning calls interrupted by restart.", m.PlanningInterrupted)
		gauge("goal_plans_estimated", "Retained goal planning calls with missing or partial usage.", m.PlanningEstimated)
		gauge("goal_plans_estimated_usd", "Recorded cost of retained goal planning calls with missing or partial usage, in USD.", m.PlanningEstimatedUSD)
		gauge("oldest_queued_seconds", "Time since the oldest queued task last changed.", m.OldestQueuedSeconds)
		gauge("daily_tasks", "Tasks created today in UTC.", m.DailyTasks)
		gauge("daily_task_limit", "Daily new task limit.", m.TaskLimit)
		gauge("daily_pr_slots_used", "New PR slots charged today in UTC.", m.DailyPRs)
		gauge("daily_pr_limit", "Daily new PR limit.", m.PRLimit)
		gauge("daily_budget_usd", "UTC daily scheduling budget in USD.", m.Budget)
		gauge("daily_spent_usd", "Estimated model spend today in UTC in USD.", m.Spent)
		gauge("reserved_usd", "Outstanding model cost reservations in USD.", m.Reserved)
		describe("tasks", "Retained tasks by current state including archived tasks.", "gauge")
		for _, state := range slices.Sorted(maps.Keys(m.Tasks)) {
			fmt.Fprintf(&b, "forgepilot_tasks{state=%q} %d\n", state, m.Tasks[state])
		}
		published := m.Tasks["pr_open"] + m.Tasks["merged"] + m.Tasks["closed"]
		gauge("task_failure_ratio", "Failed fraction of failed and published tasks.",
			float64(m.Tasks["failed"])/float64(max(1, published+m.Tasks["failed"])))

		describe("agent_calls", "Retained agent call records by outcome.", "gauge")
		fmt.Fprintf(&b, "forgepilot_agent_calls{outcome=\"ok\"} %d\n", m.OK)
		fmt.Fprintf(&b, "forgepilot_agent_calls{outcome=\"failed\"} %d\n", m.Failed)
		fmt.Fprintf(&b, "forgepilot_agent_calls{outcome=\"simulated\"} %d\n", m.Simulated)
		live := float64(max(1, m.OK+m.Failed))
		gauge("agent_call_failure_ratio", "Failure fraction of retained live calls. Explicit change requests count as completed calls.", float64(m.Failed)/live)
		gauge("agent_call_mean_duration_seconds", "Mean duration of retained live calls with known duration.", m.DurationSeconds/float64(max(1, m.DurationSamples)))
		gauge("task_calls_inflight", "Task model calls awaiting settlement.", m.TaskInFlight)
		gauge("agent_rate_limit_retries", "Same-key HTTP 429 retries in retained task model calls.", m.RateLimitRetries)
		gauge("task_calls_estimated", "Retained task model calls with incomplete or unknown usage.", m.TaskEstimated)
		gauge("task_calls_estimated_usd", "Cost of retained task model calls with incomplete or unknown usage in USD.", m.TaskEstimatedUSD)
		describe("model_tokens", "Tokens from retained live calls by direction.", "gauge")
		fmt.Fprintf(&b, "forgepilot_model_tokens{direction=\"input\"} %g\n", m.InputTokens)
		fmt.Fprintf(&b, "forgepilot_model_tokens{direction=\"output\"} %g\n", m.OutputTokens)
		describe("model_cache_tokens", "Reported read/write subsets of retained live input tokens.", "gauge")
		fmt.Fprintf(&b, "forgepilot_model_cache_tokens{operation=\"read\"} %g\n", m.CacheReadTokens)
		fmt.Fprintf(&b, "forgepilot_model_cache_tokens{operation=\"write\"} %g\n", m.CacheWriteTokens)

		gauge("go_goroutines", "Current Go goroutines.", runtime.NumGoroutine())
		samples := []rt.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/cpu/classes/user:cpu-seconds"}}
		rt.Read(samples)
		if samples[0].Value.Kind() == rt.KindUint64 {
			gauge("go_heap_objects_bytes", "Go heap memory occupied by allocated objects.", samples[0].Value.Uint64())
		}
		if samples[1].Value.Kind() == rt.KindFloat64 {
			counter("go_user_cpu_seconds_total", "Estimated user Go CPU time since process start.", samples[1].Value.Float64())
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, b.String())
	}
}
