package pilot

// MetricSnapshot contains bounded aggregates only. Scraping must never copy
// patches, prompts, credentials, names or arbitrary strings to the exporter.
type MetricSnapshot struct {
	Ready, Paused, StorageFault, RunnerConfigured, RunnerDown, Demo bool
	Workers, Active, DailyTasks, TaskLimit, DailyPRs, PRLimit       int
	Spent, Reserved, Budget, OldestQueuedSeconds                    float64
	Tasks                                                           map[string]int
	Simulated, OK, Failed                                           int
	InputTokens, OutputTokens, DurationSeconds                      float64
	CacheReadTokens, CacheWriteTokens                               float64
}

// Metrics reads a consistent view under the scheduler mutex. Unlike View it
// does not encode task data or alter the day rollover on a read-only request.
func (e *Engine) Metrics() MetricSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	at := now()
	m := MetricSnapshot{
		Ready: e.fault == nil && !e.runnerDown, Paused: e.db.Paused,
		StorageFault: e.fault != nil, RunnerConfigured: e.runnerProbe != nil, RunnerDown: e.runnerDown,
		Demo: e.db.Mode == "demo", Workers: e.cfg.Workers, Active: len(e.active),
		Budget: e.cfg.Budget, Reserved: e.reserved, TaskLimit: e.cfg.Daily, PRLimit: e.cfg.PRs,
		Tasks: map[string]int{
			"queued": 0, "running": 0, "testing": 0, "reviewing": 0,
			"awaiting_approval": 0, "publishing": 0, "pr_open": 0,
			"failed": 0, "cancelled": 0, "closed": 0, "merged": 0,
		},
	}
	if e.db.Day == at.Format("2006-01-02") {
		m.DailyTasks, m.DailyPRs, m.Spent = e.db.Today, e.db.PRs, e.db.Spent
	}
	for _, t := range e.db.Tasks {
		if _, known := m.Tasks[t.Status]; known {
			m.Tasks[t.Status]++
		}
		if t.Status == "queued" && !t.Updated.IsZero() {
			m.OldestQueuedSeconds = max(m.OldestQueuedSeconds, at.Sub(t.Updated).Seconds())
		}
		for i := range t.Calls {
			call := &t.Calls[i]
			switch call.Status {
			case "ok":
				m.OK++
			case "failed":
				m.Failed++
			case "simulated":
				m.Simulated++
				continue
			default:
				continue
			}
			u := call.Usage.Normalized()
			m.InputTokens += float64(u.Input)
			m.OutputTokens += float64(u.Output)
			m.CacheReadTokens += float64(u.CacheRead)
			m.CacheWriteTokens += float64(u.CacheWrite)
			m.DurationSeconds += float64(max(0, call.Duration)) / 1000
		}
	}
	return m
}
