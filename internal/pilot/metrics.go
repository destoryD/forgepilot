package pilot

// MetricSnapshot contains bounded aggregates only. Scraping must never copy
// patches, prompts, credentials, names or arbitrary strings to the exporter.
type MetricSnapshot struct {
	Ready, Paused, StorageFault, RunnerConfigured, RunnerDown, Demo bool
	RunnerChecks, RunnerFailedChecks, RunnerConsecutiveFailures     int
	RunnerLastCheckSeconds, RunnerLastChangeSeconds                 int64
	RunnerLastCheckDurationSeconds                                  float64
	Workers, Active, DailyTasks, TaskLimit, DailyPRs, PRLimit       int
	Spent, Reserved, Budget, OldestQueuedSeconds                    float64
	Tasks                                                           map[string]int
	Simulated, OK, Failed                                           int
	PlanningInterrupted, PlanningEstimated                          int
	PlanningEstimatedUSD                                            float64
	TaskEstimated, TaskInFlight, DurationSamples                    int
	TaskEstimatedUSD                                                float64
	InputTokens, OutputTokens, DurationSeconds                      float64
	CacheReadTokens, CacheWriteTokens                               float64
	GitHubCooldownSeconds                                           float64
	RateLimitRetries                                                int
}

// Metrics reads a consistent view under the scheduler mutex. Unlike View it
// does not encode task data or alter the day rollover on a read-only request.
func (e *Engine) Metrics() MetricSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	at := now()
	m := MetricSnapshot{
		TaskInFlight: len(e.db.Inflight),
		Ready:        e.readyLocked(), Paused: e.db.Paused,
		StorageFault: e.fault != nil, RunnerConfigured: e.runnerProbe != nil && !e.localProbe, RunnerDown: e.runnerDown,
		Demo: e.db.Mode == "demo", Workers: e.cfg.Workers, Active: e.runningCount(),
		Budget: e.cfg.Budget, Reserved: e.reserved, TaskLimit: e.cfg.Daily, PRLimit: e.cfg.PRs,
		Tasks: map[string]int{
			"queued": 0, "running": 0, "testing": 0, "reviewing": 0,
			"awaiting_approval": 0, "publishing": 0, "pr_open": 0,
			"failed": 0, "cancelled": 0, "closed": 0, "merged": 0,
		},
	}
	if e.db.Mode == "live" {
		// Copy only completed observations under the scheduler lock. The
		// runner endpoint is admin-only; never export its failure reason.
		if p := e.runnerProbe; p != nil && p.checks > 0 {
			m.RunnerChecks, m.RunnerFailedChecks, m.RunnerConsecutiveFailures = p.checks, p.failed, p.consecutive
			m.RunnerLastCheckSeconds, m.RunnerLastChangeSeconds = p.checked.Unix(), p.changed.Unix()
			m.RunnerLastCheckDurationSeconds = float64(p.latencyMS) / 1000
		}
		if until := githubRetryAt(e.githubLimit()); until.After(at) {
			m.GitHubCooldownSeconds = until.Sub(at).Seconds()
		}
	}
	if e.db.Day == at.Format("2006-01-02") {
		m.DailyTasks, m.DailyPRs, m.Spent = e.db.Today, e.db.PRs, e.db.Spent
	}
	for _, p := range e.db.Plans {
		// Standalone planning stores the estimate flag on its receipt.
		// Pass it on the local call copy for the same latency rule as reports.
		p.Call.Estimated = p.Estimated || p.Call.Estimated
		if p.Call.Estimated {
			m.PlanningEstimated++
			m.PlanningEstimatedUSD += p.Call.Cost
		}
		if p.Call.Status == "interrupted" {
			m.PlanningInterrupted++
		}
		m.addCall(p.Call)
	}
	for _, t := range e.db.Tasks {
		if _, known := m.Tasks[t.Status]; known {
			m.Tasks[t.Status]++
		}
		if t.Status == "queued" && !t.Updated.IsZero() {
			m.OldestQueuedSeconds = max(m.OldestQueuedSeconds, at.Sub(t.Updated).Seconds())
		}
		for i := range t.Calls {
			if t.Calls[i].Estimated {
				m.TaskEstimated++
				m.TaskEstimatedUSD += t.Calls[i].Cost
			}
			m.addCall(t.Calls[i])
		}
	}
	return m
}

func (m *MetricSnapshot) addCall(call CallRecord) {
	switch call.Status {
	case "ok":
		m.OK++
	case "failed":
		m.Failed++
	case "simulated":
		m.Simulated++
		return
	default:
		return
	}
	u := call.Usage.Normalized()
	m.RateLimitRetries += int(call.RateLimitRetries)
	m.InputTokens += float64(u.Input)
	m.OutputTokens += float64(u.Output)
	m.CacheReadTokens += float64(u.CacheRead)
	m.CacheWriteTokens += float64(u.CacheWrite)
	if !call.Estimated || u.Input > 0 || u.Output > 0 {
		m.DurationSamples++
		m.DurationSeconds += float64(max(0, call.Duration)) / 1000
	}
}
