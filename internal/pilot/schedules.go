package pilot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

const maxSchedules = 32

// A plan binds a scanner to the deployed branch. Replacing the repository
// configuration cannot redirect an existing plan to a different branch.
type Schedule struct {
	ID          string        `json:"id"`
	Repo        string        `json:"repo"`
	Base        string        `json:"base"`
	Source      string        `json:"source"`
	Cron        string        `json:"cron"`
	Enabled     bool          `json:"enabled"`
	Created     time.Time     `json:"created_at"`
	Updated     time.Time     `json:"updated_at"`
	LastMinute  time.Time     `json:"last_minute,omitzero"`
	LastStatus  string        `json:"last_status,omitempty"`
	LastError   string        `json:"last_error,omitempty"`
	LastAdded   int           `json:"last_added"`
	MaxNewTasks scheduleLimit `json:"max_new_tasks,omitzero"`
	// Only running and interrupted claims need a marker. Older ones could
	// retain the initial zero. Finished runs already have a final count.
	LastAddedKnown bool `json:"last_added_known,omitempty"`
	cancel         context.CancelFunc
	runLimit       int // only populated on the worker's private copy
}

type ScheduleCommand struct {
	Action      string        `json:"action"`
	ID          string        `json:"id"`
	Repo        string        `json:"repo"`
	Source      string        `json:"source"`
	Cron        string        `json:"cron"`
	Enabled     *bool         `json:"enabled"`
	ConfirmLive bool          `json:"confirm_live"`
	MaxNewTasks scheduleLimit `json:"max_new_tasks,omitzero"`
	Revision    string        `json:"revision,omitempty"`
}

// ScheduleGroup is computed for a single UTC minute, never persisted.
type ScheduleGroup struct {
	Plans          int `json:"plans"`
	EffectiveLimit int `json:"effective_limit"`
}

type ScheduleView struct {
	Schedule
	Available      bool           `json:"available"`
	EffectiveLimit int            `json:"effective_limit"`
	Revision       string         `json:"revision"`
	Next           time.Time      `json:"next_run,omitzero"`
	NextGroup      *ScheduleGroup `json:"next_group,omitempty"`
}

type ScheduleBoard struct {
	Mode         string         `json:"mode"`
	Paused       bool           `json:"paused"`
	StorageFault bool           `json:"storage_fault"`
	Max          int            `json:"max_schedules"`
	ScanLimit    int            `json:"scan_limit"`
	QuotaDay     string         `json:"quota_day"`
	Remaining    int            `json:"remaining"`
	Repositories []string       `json:"repositories"`
	Scanners     []string       `json:"scanners"`
	Schedules    []ScheduleView `json:"schedules"`
}

func scheduleSource(mode, source string) bool {
	return fileScanner(source) || mode == "live" && (source == "issue" || source == "ci")
}

func (e *Engine) scheduleAvailable(s Schedule) bool {
	repo, ok := e.cfg.repo(s.Repo)
	return ok && repo.Base == s.Base && !e.disabled(s.Repo) && scheduleSource(e.cfg.Mode, s.Source) && slices.Contains(e.cfg.Scanners, s.Source)
}

func (e *Engine) ScheduleBoard() ScheduleBoard {
	e.mu.Lock()
	defer e.mu.Unlock()
	b := ScheduleBoard{Mode: e.cfg.Mode, Paused: e.db.Paused, StorageFault: e.fault != nil, Max: maxSchedules, Repositories: []string{}, Scanners: []string{}, Schedules: []ScheduleView{}}
	for _, r := range e.cfg.Repos {
		if !e.disabled(r.Name) {
			b.Repositories = append(b.Repositories, r.Name)
		}
	}
	for _, s := range e.cfg.Scanners {
		if scheduleSource(e.cfg.Mode, s) {
			b.Scanners = append(b.Scanners, s)
		}
	}
	b.ScanLimit = int(e.cfg.Workflow.effective().ScanLimit)
	settings := e.revision()
	asOf := now()
	// Daily seats are shared, not reserved by a future occurrence. Never
	// fold today's remaining seats into a plan's cap or edit revision.
	b.QuotaDay = e.accountingDay(asOf)
	b.Remaining = e.remainingTasksLocked(b.QuotaDay)
	// A currently running scan may finish before the next occurrence.
	// Forecast all rows against the same snapshot of future eligibility.
	plans := slices.Clone(e.db.Schedules)
	for i := range plans {
		plans[i].cancel = nil
	}
	for _, s := range plans {
		v := ScheduleView{Schedule: s, Available: e.scheduleAvailable(s)}
		v.EffectiveLimit = stricterScanLimit(b.ScanLimit, s.MaxNewTasks.value)
		v.Revision = e.scheduleRevision(s, settings)
		if v.Available && s.Enabled && !b.Paused && !b.StorageFault {
			p, _ := parseCron(s.Cron)
			start := asOf
			if s.LastMinute.After(start) {
				start = s.LastMinute
			}
			if s.Updated.After(start) {
				start = s.Updated
			}
			v.Next = p.next(start)
			// Each pass skips one of at most maxSchedules recorded minutes.
			for !v.Next.IsZero() && scheduleMinuteClaimed(plans, s, v.Next) {
				v.Next = p.next(v.Next)
			}
			if !v.Next.IsZero() {
				group, _ := scheduleGroup(plans, s, v.Next, b.ScanLimit)
				if group.Plans > 1 {
					v.NextGroup = &group
				}
			}
		}
		b.Schedules = append(b.Schedules, v)
	}
	return b
}

func (e *Engine) scheduleIndex(id string) int {
	return slices.IndexFunc(e.db.Schedules, func(s Schedule) bool { return s.ID == id })
}

type scheduleKey struct {
	repo, base, source string
	pattern            cronPattern
}

func (s Schedule) key() (scheduleKey, error) {
	p, err := parseCron(s.Cron)
	if err != nil {
		return scheduleKey{}, err
	}
	return scheduleKey{strings.ToLower(s.Repo), s.Base, s.Source, p}, nil
}

func (e *Engine) validateSchedules() error {
	if len(e.db.Schedules) > maxSchedules {
		return errors.New("too many schedules")
	}
	ids := map[string]bool{}
	keys := map[scheduleKey]bool{}
	for i := range e.db.Schedules {
		s := &e.db.Schedules[i]
		if !s.MaxNewTasks.valid() || e.db.Schema < 10 && s.MaxNewTasks.set {
			return errScheduleLimit
		}
		key, err := s.key()
		if err != nil || keys[key] || ids[s.ID] || len(s.ID) != 16 || strings.Trim(s.ID, "0123456789abcdef") != "" ||
			!forge.ValidTarget(s.Repo, s.Base) || !scheduleSource(e.db.Mode, s.Source) || s.Created.IsZero() || s.Updated.Before(s.Created) || key.pattern.next(s.Created).IsZero() {
			return errors.New("invalid or duplicate schedule")
		}
		ids[s.ID], keys[key] = true, true
		if s.LastMinute.IsZero() != (s.LastStatus == "") || s.LastAdded < 0 || len(s.LastError) > 512 ||
			s.LastAddedKnown && (e.db.Schema != 10 || s.LastStatus != "running" && s.LastStatus != "interrupted") ||
			!s.LastMinute.IsZero() && (!s.LastMinute.Equal(s.LastMinute.Truncate(time.Minute)) || !key.pattern.matches(s.LastMinute) || !s.LastMinute.After(s.Created)) {
			return errors.New("invalid schedule run record")
		}
		switch s.LastStatus {
		case "", "ok", "failed", "cancelled", "interrupted", "unavailable", "coalesced":
		case "running":
			if s.cancel == nil {
				s.LastStatus = "interrupted"
				s.LastError = "服务中断，当前时段不补跑"
			}
		default:
			return errors.New("invalid schedule status")
		}
	}
	return nil
}

// UpdateSchedule serializes edits and the durable minute claim with normal
// task writes. A failed disable never cancels the still-persisted active plan.
func (e *Engine) UpdateSchedule(req ScheduleCommand) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return "", errors.New("请先修复数据存储")
	}
	if !req.MaxNewTasks.valid() {
		return "", errScheduleLimit
	}
	if req.Revision != "" && req.Action != "limit" || req.MaxNewTasks.set && req.Action != "create" && req.Action != "limit" {
		return "", errors.New("请单独修改定时扫描的新增任务上限")
	}
	if e.cfg.Mode == "live" && (req.Action == "create" || req.Action == "enable" || req.Action == "limit") && !req.ConfirmLive {
		return "", errors.New("请确认正式环境定时扫描可能产生模型费用和草稿 PR")
	}
	previous := e.db.Schedules
	plans := slices.Clone(previous)
	var stop context.CancelFunc
	id := req.ID
	switch req.Action {
	case "create":
		if req.ID != "" || req.Enabled == nil {
			return "", errors.New("创建计划时须指定是否启用，不能指定编号")
		}
		at := now()
		repo, ok := e.cfg.repo(req.Repo)
		s := Schedule{Repo: req.Repo, Base: repo.Base, Source: req.Source, Cron: req.Cron, Enabled: *req.Enabled, Created: at, Updated: at}
		s.MaxNewTasks = req.MaxNewTasks
		if !ok || !e.scheduleAvailable(s) {
			return "", errors.New("请选择已启用的仓库和扫描来源")
		}
		key, err := s.key()
		if err != nil {
			return "", err
		}
		if key.pattern.next(at).IsZero() {
			return "", errors.New("Cron 表达式没有可执行的日期")
		}
		s.Cron = strings.Join(strings.Fields(req.Cron), " ")
		for _, old := range plans {
			existing, _ := old.key()
			if existing == key {
				if old.MaxNewTasks.value != s.MaxNewTasks.value {
					return "", errors.New("已有相同计划，请在现有计划中修改新增任务上限")
				}
				if old.Enabled == s.Enabled {
					return old.ID, nil
				}
				return "", errors.New("已有相同计划，请直接修改启用状态")
			}
		}
		if len(plans) >= maxSchedules {
			return "", errors.New("最多保留 32 条定时计划")
		}
		s.ID = digest(s)[:16]
		if e.scheduleIndex(s.ID) >= 0 {
			return "", errors.New("计划编号冲突，请重试")
		}
		id = s.ID
		plans = append(plans, s)
	case "limit":
		i := e.scheduleIndex(id)
		if i < 0 || req.Repo != "" || req.Source != "" || req.Cron != "" || req.Enabled != nil || !req.MaxNewTasks.set {
			return "", errors.New("修改上限须指定现有计划、版本与新增任务上限")
		}
		s := &plans[i]
		if s.cancel != nil || s.LastStatus == "running" || req.Revision != e.scheduleRevision(*s, e.revision()) {
			return "", errors.New("计划正在运行或计划和设置已变化，请刷新后重新核对")
		}
		if s.MaxNewTasks.value == req.MaxNewTasks.value {
			return id, nil
		}
		at := now()
		if !at.After(s.Updated) {
			return "", errors.New("服务器时间未前进，请校准后重试")
		}
		s.Updated, s.MaxNewTasks = at, req.MaxNewTasks
	case "enable", "disable", "remove":
		if id == "" || req.Repo != "" || req.Source != "" || req.Cron != "" || req.Enabled != nil {
			return "", errors.New("操作已有计划时只需指定编号和操作")
		}
		i := e.scheduleIndex(id)
		if i < 0 {
			return "", errors.New("目标计划已不存在，请刷新")
		}
		s := &plans[i]
		if req.Action == "remove" {
			if s.cancel != nil {
				return "", errors.New("计划正在运行，请先停用并等待扫描停止")
			}
			plans = slices.Delete(plans, i, i+1)
		} else {
			enabled := req.Action == "enable"
			if s.Enabled == enabled {
				return id, nil
			}
			if enabled && (!e.scheduleAvailable(*s) || s.cancel != nil) {
				return "", errors.New("仓库、基准分支或扫描来源已变更，或上次运行尚未结束")
			}
			s.Enabled = enabled
			s.Updated = now()
			if s.Updated.Before(s.Created) {
				return "", errors.New("服务器时间已回退，请先校准时间")
			}
			if !enabled {
				stop = s.cancel
			}
		}
	default:
		return "", errors.New("不支持的计划操作")
	}
	e.db.Schedules = plans
	if err := e.save(); err != nil {
		e.db.Schedules = previous
		return "", errors.New("计划保存失败，请检查数据存储")
	}
	if stop != nil {
		stop()
	}
	return id, nil
}
