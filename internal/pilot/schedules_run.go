package pilot

import (
	"context"
	"errors"
	"slices"
	"time"
)

// The caller holds e.mu and supplies accountingDay(at). Project a fresh
// allowance after midnight without rolling the ledger on a read.
func (e *Engine) remainingTasksLocked(day string) int {
	if day != e.db.Day {
		return e.cfg.Daily
	}
	return max(0, e.cfg.Daily-e.db.Today)
}

// A write may have failed after the minute claim. Never report a skip
// due to task limits when storage has already stopped the scheduler.
func (e *Engine) scheduleSlotsLocked() (int, error) {
	if e.fault != nil {
		return 0, errors.New("请先修复数据存储")
	}
	n := e.remainingTasksLocked(e.accountingDay(now()))
	if n == 0 {
		return 0, quota
	}
	return n, nil
}

// Only evaluate a newly reached UTC minute. No catch-up after downtime, a
// long scan or a paused interval. Only previews can yield the scan mutex.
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
	} else if scheduleMinuteClaimed(e.db.Schedules, *s, minute) {
		s.LastStatus = "coalesced"
	}
	s.LastAddedKnown = s.LastStatus == "running"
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
	_, err := e.automaticScan(child, plan.Source, plan.Repo, &plan)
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
	s.LastAddedKnown = s.LastStatus == "interrupted"
	// save sets the engine fault and pauses further work if persistence fails.
	_ = e.save()
}
