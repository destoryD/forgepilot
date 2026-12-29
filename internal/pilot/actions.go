package pilot

import (
	"errors"
	"slices"
	"time"
)

// The action list shows only transitions. A duplicate request for the
// current queue state succeeds without changing timestamps or writing state.
var taskControlSettled = errors.New("任务已经处于目标状态")

// Batch changes either every requested task or none. All validation, the
// single state replacement, and signalling active workers share the claim lock.
func (e *Engine) Batch(ids []string, action string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return errors.New("请先修复数据存储")
	}
	if len(ids) == 0 || len(ids) > 200 {
		return errors.New("每次请选择 1–200 个任务")
	}
	selected := make(map[string]*Task, len(ids))
	for _, id := range ids {
		if _, exists := selected[id]; exists || id == "" {
			return errors.New("任务编号为空或重复")
		}
		selected[id] = nil
	}
	for _, t := range e.db.Tasks {
		if _, ok := selected[t.ID]; ok {
			selected[t.ID] = t
		}
	}
	changes := make([]string, 0, len(ids))
	checked := goalVisibility{}
	for _, id := range ids {
		t := selected[id]
		if t == nil {
			return errors.New("找不到任务")
		}
		if err := e.checkAction(t, action, checked); err == taskControlSettled {
			continue
		} else if err != nil {
			return err
		}
		changes = append(changes, id)
	}
	if len(changes) == 0 {
		return nil
	}
	ids = changes
	if action == "retry" && e.retryConflict(selected) {
		return duplicate
	}

	original := e.db.Tasks
	before := make([]Task, len(ids))
	for i, id := range ids {
		t := selected[id]
		before[i] = *t
		t.Logs = slices.Clone(t.Logs)
		switch action {
		case "pause":
			t.Paused = true
			t.move("queued", "操作员暂停此任务的调度")
		case "resume":
			t.Paused = false
			t.move("queued", "操作员恢复此任务的调度")
		case "cancel":
			t.Paused = false
			t.move("cancelled", "操作员取消任务")
		case "retry":
			t.Next = time.Time{}
			t.Max = t.Attempt + 1 + e.cfg.Retries
			// Keep prior review feedback. A billing alert is for the
			// operator and should not become new model instructions.
			if t.Error != "" && !t.interruptedCall() {
				t.Feedback = t.Error
			}
			t.Error = ""
			t.move("queued", "操作员重新提交")
		case "archive":
			t.Archived = true
			t.move(t.Status, "操作员归档任务")
		case "restore":
			t.Archived = false
			t.move(t.Status, "操作员恢复任务")
		case "prioritize":
			t.Prioritized = true
			t.move("queued", "操作员将任务移至队首")
		}
	}
	if action == "prioritize" {
		// claim reads from the tail. Preserve both the supplied priority
		// order and the relative order of every other task, including delays.
		reordered := make([]*Task, 0, len(original))
		for _, t := range original {
			if selected[t.ID] == nil {
				reordered = append(reordered, t)
			}
		}
		for _, id := range slices.Backward(ids) {
			reordered = append(reordered, selected[id])
		}
		e.db.Tasks = reordered
	}
	if err := e.save(); err != nil {
		e.db.Tasks = original
		for i, id := range ids {
			*selected[id] = before[i]
		}
		return errors.New("任务更新写入失败，调度已暂停")
	}
	if action == "cancel" {
		for _, id := range ids {
			if stop := e.active[id]; stop != nil {
				stop()
			}
		}
	}
	return nil
}

// Only a failed publication may be retried with its journal intact. Dropping
// the journal could lose a PR whose creation succeeded but whose response did not.
func (e *Engine) checkAction(t *Task, action string, checked goalVisibility) error {
	_, active := e.active[t.ID]
	_, pending := e.db.Pending[t.ID]
	if t.Archived && action != "restore" {
		return errors.New("请先恢复已归档任务")
	}
	switch action {
	case "pause", "resume":
		if active || t.Status != "queued" {
			return errors.New("只能暂停或恢复尚未领取的排队任务")
		}
		if action == "resume" {
			if r, ok := e.cfg.repo(t.Repo); !ok || r.Base != t.Base || e.disabled(t.Repo) {
				return errors.New("仓库已停用、已移除或目标分支已变更")
			} else if e.hideTaskContent(t, checked) {
				return errTaskPathScope
			}
		}
		if t.Paused == (action == "pause") {
			return taskControlSettled
		}
	case "cancel":
		if pending || !slices.Contains([]string{"queued", "running", "testing", "reviewing"}, t.Status) {
			return errors.New("该任务当前无法取消")
		}
	case "archive":
		done := slices.Contains([]string{"merged", "closed", "failed", "cancelled"}, t.Status)
		if active || pending || !(done || e.cfg.Mode == "demo" && t.Status == "pr_open") {
			return errors.New("只能归档已结束且没有待处理发布的任务")
		}
	case "restore":
		if !t.Archived {
			return errors.New("只能恢复已归档任务")
		}
	case "retry", "prioritize":
		if r, ok := e.cfg.repo(t.Repo); !ok || r.Base != t.Base || e.disabled(t.Repo) {
			return errors.New("仓库已停用、已移除或目标分支已变更")
		} else if e.hideTaskContent(t, checked) {
			return errTaskPathScope
		}
		if action == "retry" {
			if active || !(t.Status == "failed" || t.Status == "cancelled" && !pending) {
				return errors.New("只能重试已停止的失败或取消任务")
			}
		} else if active || t.Status != "queued" || t.Paused {
			return errors.New("只能将未暂停的排队任务移至队首")
		}
	default:
		return errors.New("不支持的操作")
	}
	return nil
}

// Follow enqueue's logical key semantics. Two cancelled tasks with the same
// key can exist, but may not both be retried, even within the same batch.
func (e *Engine) retryConflict(selected map[string]*Task) bool {
	keys := make(map[string]bool, len(selected))
	for _, t := range selected {
		if keys[t.Key] {
			return true
		}
		keys[t.Key] = true
	}
	for _, t := range e.db.Tasks {
		if !keys[t.Key] || selected[t.ID] != nil {
			continue
		}
		if _, pending := e.db.Pending[t.ID]; pending || e.active[t.ID] != nil {
			return true
		}
		if t.Status != "cancelled" && !(t.Source == "manual" && (t.Status == "merged" || t.Status == "closed")) {
			return true
		}
	}
	return false
}
