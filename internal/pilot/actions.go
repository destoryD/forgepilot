package pilot

import (
	"errors"
	"maps"
	"slices"
	"strings"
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
	if action == "retry" && e.retryConflict(selected) {
		return duplicate
	}
	return e.commitBatchLocked(changes, action, selected, e.save)
}

// The caller validates every transition under the claim lock. Queue changes
// and any associated audit event share one durable state replacement.
func (e *Engine) commitBatchLocked(ids []string, action string, selected map[string]*Task, save func() error) error {
	original := e.db.Tasks
	originalDrafts := e.db.ReviewCandidates
	if len(originalDrafts) != 0 && (action == "cancel" || action == "archive" || action == "retry") {
		e.db.ReviewCandidates = maps.Clone(originalDrafts)
		for _, id := range ids {
			delete(e.db.ReviewCandidates, id)
		}
	}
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
			msg := "操作员取消任务"
			if t.Number > 0 {
				msg += " · 保留原 PR，停止自动返修，仅同步关闭或合并状态"
			}
			if t.Number > 0 || t.Cost > 0 {
				msg += " · 如需继续，请在原任务中手动重试"
			}
			t.move("cancelled", msg)
		case "retry":
			// Only a human requeue of a known PR can override a manual
			// feedback rule. The next claim consumes this one-shot intent.
			t.ManualRepair = t.Number > 0 && t.JournalDigest == "" && e.db.Mode == "live"
			t.Next = time.Time{}
			t.Max = t.Attempt + 1 + e.cfg.Retries
			// Keep prior review feedback. A billing alert is for the
			// operator and should not become new model instructions.
			if _, saved := originalDrafts[id]; !saved && t.ReviewStop == "" && t.Error != "" && !t.interruptedCall() {
				t.Feedback = e.retryFeedback(t)
			}
			t.Error = ""
			t.move("queued", "操作员重新提交")
		case "archive":
			if _, saved := originalDrafts[id]; saved {
				// Dropping the patch also removes the one-shot review option.
				// A full retry must still use the original phase.
				t.Error = "归档已清除重审补丁。重新执行将从头开始，并按实际模型调用计费"
				if t.ReviewStop == "" {
					t.ReviewStop = reviewService
				}
			}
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
	if err := save(); err != nil {
		e.db.Tasks = original
		e.db.ReviewCandidates = originalDrafts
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

// The newest model call may be several attempts back. Repository failures
// and local context checks can finish without a new model request.
func (t *Task) latestRejection() int {
	if len(t.Calls) == 0 {
		return 0
	}
	last := t.Calls[len(t.Calls)-1].Attempt
	for _, c := range slices.Backward(t.Calls) {
		if c.Attempt != last {
			break
		}
		if c.ReviewRejected {
			return last
		}
	}
	return 0
}

func (t *Task) retryingReview() bool {
	if t.Feedback == "" || len(t.Calls) == 0 {
		return false
	}
	last := t.Calls[len(t.Calls)-1].Attempt
	if last <= 0 || last >= t.Attempt {
		return false
	}
	if t.latestRejection() != 0 {
		return true
	}
	// A returned correction carries the operator's decision instead of
	// a model refusal. Preserve it across unpaid preflights, but never
	// displace new evidence once this attempt has made a model call.
	note, ok := strings.CutPrefix(t.Feedback, approvalRejectionPrefix)
	return t.Number > 0 && t.JournalDigest == "" && ok && note != "" && goalField(note, approvalFeedbackLimit, true)
}

// Decide retains the operator's full note, whereas fail stores only a short
// summary. Match the persisted summary exactly, never a visible/redacted
// projection or just a prefix. History can be evicted independently.
func (e *Engine) retryFeedback(t *Task) string {
	if t.Status != "failed" || t.Attempt == 0 || t.JournalDigest != "" {
		return t.Error
	}
	// An interruption after review supplies no new repair instructions.
	// Match the persisted notice and a receipt from this attempt even
	// when attempt history has expired. Empty feedback selects first-only roles.
	if e.db.Mode == "live" && (t.Error == errUnpublishedReview.Error() || t.Error == unverifiedReviewStop) &&
		t.hasSuccessfulReview(t.Calls) {
		return publicText(e.redactCredential(t.Feedback))
	}
	if t.Feedback == "" {
		return t.Error
	}
	// A local preflight error describes this attempt only. It cannot
	// replace instructions from the last wave of reviewers.
	if t.retryingReview() || t.latestRejection() == t.Attempt && t.Error == clip(t.Feedback, 1500) {
		return publicText(e.redactCredential(t.Feedback))
	}
	if !goalField(t.Feedback, approvalFeedbackLimit, true) {
		return t.Error
	}
	note := approvalRejectionPrefix + t.Feedback
	if t.Error != clip(note, 1500) {
		return t.Error
	}
	if history := e.db.History[t.ID]; len(history) > 0 {
		last := history[len(history)-1]
		if last.Attempt != t.Attempt || last.Status != "awaiting_approval" || last.Decision != "reject" {
			return t.Error
		}
	}
	if publicText(note) == privateText || e.containsModelCredential(t.Feedback) {
		return privateText
	}
	return note
}

// Only a failed publication may be retried with its journal intact. Dropping
// the journal could lose a PR whose creation succeeded but whose response did not.
func (e *Engine) checkAction(t *Task, action string, checked goalVisibility) error {
	if (action == "retry" || action == "resume") && e.db.needsReview() {
		return ErrRestoreRequired
	}
	if (action == "resume" || action == "retry" || action == "prioritize") && e.unbound(t) {
		return errPRBinding
	}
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
			if e.db.Proofs[t.ID].Stage == "legacy" {
				return errLegacyPublication
			}
			if e.db.Mode == "live" && t.Number > 0 && !pending && (t.Head == "" || t.PR == "") {
				return errors.New("原 PR 记录不完整，请人工核对")
			}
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
	keys := make(map[string]*Task, len(selected))
	for _, t := range selected {
		if keys[t.Key] != nil {
			return true
		}
		keys[t.Key] = t
	}
	for _, t := range e.db.Tasks {
		if selected[t.ID] == nil && keys[t.Key] != nil && e.holdsTaskKey(t) {
			return true
		}
		// A batch may include both a protected source and a previously
		// cancelled manual copy of it. Check these even within the batch.
		if item := keys[e.cancelledCopyKey(t)]; item != nil && item.Source == "manual" && t.Repo == item.Repo && e.sameCopyDescription(t, item.Description) {
			return true
		}
	}
	return false
}
