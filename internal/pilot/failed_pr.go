package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

// Called under e.mu after the caller has checked the actor's repository grant.
// Archiving a failed repair doesn't close its original PR. A journal, on the
// other hand, may represent an unacknowledged write and must be recovered first.
func (e *Engine) canCheckFailedPR(t *Task, checked goalVisibility) bool {
	if t == nil || t.Status != "failed" || e.db.Mode != "live" || e.cfg.Mode != "live" ||
		e.fault != nil || e.db.needsReview() || e.disabled(t.Repo) || t.ApprovalID != "" || t.JournalDigest != "" ||
		t.Number <= 0 || !e.db.Bindings[t.ID].valid() || !validPullSHA(t.Head) || t.Branch == t.Base ||
		!forge.ValidTarget(t.Repo, t.Branch) || !strings.EqualFold(t.PR, fmt.Sprintf("https://github.com/%s/pull/%d", t.Repo, t.Number)) {
		return false
	}
	_, active := e.active[t.ID]
	_, pending := e.db.Pending[t.ID]
	_, proof := e.db.Proofs[t.ID]
	r, ok := e.cfg.repo(t.Repo)
	return !active && !pending && !proof && e.openAttempt(t.ID) == nil && ok && r.Base == t.Base &&
		!changedPathScope(r, t) && !e.hideTaskContent(t, checked)
}

func (e *Engine) canSyncTaskLocked(actor AccessEntry, t *Task) bool {
	current, valid := e.currentActorLocked(actor)
	return valid && t != nil && (current.Role == "admin" || current.Role == "operator") && current.AllowsRepo(t.Repo)
}

// SyncTaskPR handles only explicit check_failed requests. A stale page must
// never fall back to SyncPRs, which may schedule a paid repair.
func (e *Engine) SyncTaskPR(ctx context.Context, actor AccessEntry, id string) (string, error) {
	e.mu.Lock()
	t := e.find(id)
	if id == "" || !e.canSyncTaskLocked(actor, t) {
		e.mu.Unlock()
		return "", errors.New("任务不存在或没有同步权限")
	}
	if t.Status != "failed" {
		e.mu.Unlock()
		return "", errStalePR
	}
	if e.db.needsReview() {
		e.mu.Unlock()
		return "", ErrRestoreRequired
	}
	if !e.canCheckFailedPR(t, nil) {
		e.mu.Unlock()
		return "", errors.New("无法核对原 PR，请检查发布记录、数字身份和仓库授权")
	}
	if !e.polling.TryLock() {
		e.mu.Unlock()
		return "", errors.New("正在同步 PR，请稍后再试")
	}
	defer e.polling.Unlock()
	r, _ := e.cfg.repo(t.Repo)
	number, binding := t.Number, e.db.Bindings[id]
	revision, task := e.revision(), digest(t)
	timeout := time.Duration(e.cfg.Workflow.effective().PollTimeout) * time.Second
	e.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if until := githubRetryAt(e.githubLimit()); !until.IsZero() {
		return "", &forge.RateLimitError{RetryAt: until}
	}
	sub, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	s, err := e.readPullIdentity(sub, r, number)
	if until := githubRetryAt(err); !until.IsZero() {
		return "", &forge.RateLimitError{RetryAt: until}
	}
	if err != nil {
		return "", errors.New("无法核对 GitHub PR，请检查仓库权限和网络")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t = e.find(id)
	if !e.canSyncTaskLocked(actor, t) || !e.canCheckFailedPR(t, nil) || e.db.Bindings[id] != binding ||
		e.revision() != revision || digest(t) != task || sub.Err() != nil {
		return "", errStalePR
	}
	if !binding.matches(s) {
		return "", errPRReplaced
	}
	if s.HeadSHA != t.Head || !validPullSHA(s.BaseSHA) || s.HeadRef != t.Branch || s.BaseRef != t.Base ||
		s.Failed || s.Conflict || s.ChangesRequested || s.State != "open" && s.MergeabilityUnknown {
		return "", errStalePR
	}
	var summary string
	switch s.State {
	case "open":
		return "原 PR 仍开放，已保留任务失败状态和原因，未触发返修", nil
	case "merged":
		summary = "原 PR 已合并，本次仅核对状态，未发布改动"
	case "closed":
		summary = "原 PR 已关闭，本次仅核对状态，未发布改动"
	default:
		return "", errStalePR
	}
	// The latest failed proposal may have replaced Files, Diff and Summary.
	// Only published paths belong to the PR. Do not fabricate a new attempt.
	before := *t
	t.Logs = slices.Clone(t.Logs)
	t.Files = slices.Clone(t.PathInfo.Published)
	t.Diff, t.Feedback, t.Error, t.Summary = "", "", "", summary
	t.Next = time.Time{}
	t.move(s.State, summary)
	if e.save() != nil {
		*t = before
		return "", errors.New("无法保存核对结果，请检查数据卷")
	}
	return summary, nil
}
