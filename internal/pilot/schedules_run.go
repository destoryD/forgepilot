package pilot

import (
	"context"
	"slices"
	"time"
)

// Only evaluate a newly reached UTC minute. No catch-up after downtime, a
// long scan or a paused interval. Manual, periodic and cron scans all pass
// through ScanRepository's single-flight gate.
func (e *Engine) runSchedules(ctx context.Context) {
	for ctx.Err() == nil {
		next := now().Truncate(time.Minute).Add(time.Minute)
		if !sleep(ctx, time.Until(next)) {
			return
		}
		e.tickSchedules(ctx, now)
	}
}

func (e *Engine) tickSchedules(ctx context.Context, clock func() time.Time) {
	minute := clock().UTC().Truncate(time.Minute)
	e.mu.Lock()
	var ids []string
	if !e.db.Paused && e.fault == nil {
		for _, s := range e.db.Schedules {
			if s.Enabled {
				ids = append(ids, s.ID)
			}
		}
	}
	e.mu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil || !clock().UTC().Truncate(time.Minute).Equal(minute) {
			return
		}
		e.executeSchedule(ctx, id, minute)
	}
}

// Write the minute claim before any repository reads. The saved claim also
// prevents duplicate invocations on restart or a backwards clock adjustment.
func (e *Engine) claimSchedule(ctx context.Context, id string, minute time.Time) (Schedule, context.Context, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := e.scheduleIndex(id)
	if i < 0 || e.db.Paused || e.fault != nil || ctx.Err() != nil {
		return Schedule{}, nil, false
	}
	s := &e.db.Schedules[i]
	if !s.Enabled || s.cancel != nil || !minute.After(s.Updated) || !minute.After(s.LastMinute) {
		return Schedule{}, nil, false
	}
	p, err := parseCron(s.Cron)
	if err != nil || !p.matches(minute) {
		return Schedule{}, nil, false
	}
	previous := slices.Clone(e.db.Schedules)
	s.LastMinute, s.LastStatus, s.LastError, s.LastAdded = minute, "running", "", 0
	if !e.scheduleAvailable(*s) {
		s.LastStatus, s.LastError = "unavailable", "仓库、基准分支或扫描来源不可用"
	} else {
		for _, other := range e.db.Schedules {
			if other.ID != id && other.Repo == s.Repo && other.Base == s.Base && other.Source == s.Source && other.LastMinute.Equal(minute) {
				s.LastStatus = "coalesced"
				break
			}
		}
	}
	var child context.Context
	var limit int
	if s.LastStatus == "running" {
		limit = e.claimMatchingSchedules(*s, minute)
		child, s.cancel = context.WithCancel(ctx)
	}
	if err := e.save(); err != nil {
		if s.cancel != nil {
			s.cancel()
		}
		e.db.Schedules = previous
		return Schedule{}, nil, false
	}
	plan := *s
	plan.runLimit = limit
	return plan, child, child != nil
}

func (e *Engine) executeSchedule(ctx context.Context, id string, minute time.Time) {
	plan, child, claimed := e.claimSchedule(ctx, id, minute)
	if !claimed {
		return
	}
	defer plan.cancel()
	added, err := e.scanRepository(child, plan.Source, plan.Repo, plan.runLimit)
	e.mu.Lock()
	defer e.mu.Unlock()
	i := e.scheduleIndex(id)
	if i < 0 {
		return
	}
	s := &e.db.Schedules[i]
	if !minute.Equal(s.LastMinute) {
		return
	}
	s.LastAdded = added
	s.cancel = nil
	switch {
	case ctx.Err() != nil:
		s.LastStatus, s.LastError = "interrupted", "服务中断，当前时段不补跑"
	case child.Err() != nil:
		s.LastStatus, s.LastError = "cancelled", "停用计划时中止扫描"
	case err != nil:
		s.LastStatus, s.LastError = "failed", clip(err.Error(), 350)
	default:
		s.LastStatus = "ok"
	}
	// save sets the engine fault and pauses further work if persistence fails.
	_ = e.save()
}
