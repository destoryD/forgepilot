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

var (
	errIssueChanged     = errors.New("GitHub Issue 已关闭、失去授权或需求有变，已停止自动执行")
	errIssuePolicy      = errors.New("Issue 编号、仓库、扫描设置或标签授权已变化，已停止自动执行，请核对来源")
	errIssueUnavailable = errors.New("暂时无法核对 GitHub Issue，本次请求已停止，请检查 GitHub 权限与网络")
	errIssueDenied      = errors.New("无法读取 GitHub Issue，请检查访问凭据和 Issues 读取权限后手动重试")
	errIssueLimited     = errors.New("GitHub 限流，暂时无法核对 Issue")
)

// All roles in a dispatch share negative results, never an affirmative grant.
// Only read or update this latch while holding e.mu.
type issueObservation struct{ stop error }

func issueCandidate(repo string, i forge.Issue) candidate {
	return candidate{repo, "issue", fmt.Sprint(i.Number), clip(fmt.Sprintf("#%d %s", i.Number, i.Title), 220), i.Body, nil}
}

// An observation made outside the lock is useful only for the original task,
// configuration and attempt. Repeat these checks under the lock before
// registering a model call or publishing a previously unsent patch.
func (e *Engine) issuePolicyLocked(t Task) error {
	if t.Source != "issue" || e.db.Mode != "live" {
		return nil
	}
	if t.issueCheck == nil || t.dispatch == nil || t.IssueNumber <= 0 {
		return errIssuePolicy
	}
	if t.issueCheck.stop != nil {
		return t.issueCheck.stop
	}
	current := e.find(t.ID)
	if current == nil || current.Status == "cancelled" {
		return context.Canceled
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || current.Attempt != t.Attempt || current.Repo != t.Repo || r.Base != t.Base || current.Base != t.Base ||
		current.Source != t.Source || current.IssueNumber != t.IssueNumber || current.Title != t.Title || current.Description != t.Description ||
		current.Number != t.Number || e.disabled(t.Repo) || e.hideTaskContent(current, nil) ||
		!slices.Contains(e.cfg.Scanners, "issue") || !slices.Contains(t.dispatch.Scanners, "issue") ||
		!strings.EqualFold(t.dispatch.Label, e.cfg.Label) || t.dispatch.Label == "" || strings.Contains(t.dispatch.Label, ",") {
		t.issueCheck.stop = errIssuePolicy
		return errIssuePolicy
	}
	return nil
}

// Check a single issue. A labelled listing is paginated and cannot prove
// that a missing issue was withdrawn.
func (e *Engine) checkIssue(ctx context.Context, t Task) error {
	if t.Source != "issue" || t.dispatch != nil && t.dispatch.Mode == "demo" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	err := e.issuePolicyLocked(t)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if until := githubRetryAt(e.githubLimit()); !until.IsZero() {
		return issueRateLimit(until)
	}
	sub, cancel := context.WithTimeout(ctx, time.Duration(t.dispatch.Workflow.effective().PollTimeout)*time.Second)
	defer cancel()
	i, err := e.forge.CheckIssue(sub, t.Repo, t.dispatch.Label, t.IssueNumber)
	if ctx.Err() != nil {
		return context.Canceled
	}
	until := githubRetryAt(err)
	var stop error
	switch {
	case errors.Is(err, forge.ErrIssueDenied):
		stop = errIssueDenied
	case errors.Is(err, forge.ErrIssueChanged):
		stop = errIssueChanged
	case !until.IsZero():
		stop = issueRateLimit(until)
	case err != nil || sub.Err() != nil:
		// Never expose a server diagnostic or wrap a transport timeout: the
		// model fallback policy must not treat GitHub as a failed provider.
		stop = errIssueUnavailable
	default:
		c := issueCandidate(t.Repo, i)
		if i.Number != t.IssueNumber || c.title != t.Title || clip(c.description, 8000) != t.Description {
			stop = errIssueChanged
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.issuePolicyLocked(t); err != nil {
		return err
	}
	t.issueCheck.stop = stop
	return stop
}

func issueRateLimit(until time.Time) error {
	return errors.Join(errIssueLimited, &forge.RateLimitError{RetryAt: until})
}

// A saved ref does not tell us whether a branch was already pushed. Ask
// GitHub again only on a path that can still modify it or submit a PR.
// After sealing the PR receipt, verify the local grant again without adding
// a new remote dependency between the last GitHub read and the write.
func (e *Engine) guardIssueWrite(ctx context.Context, job Task, proof forge.PublicationProof, op forge.PublicationWrite) error {
	switch op {
	case forge.BeforeRefWrite, forge.BeforePullCheckpoint:
		if proof.Stage != "ref" {
			return forge.ErrPublicationConflict
		}
		if err := e.checkIssue(ctx, job); err != nil {
			return err
		}
	case forge.BeforePullWrite:
		if proof.Stage != "create" && proof.Stage != "patch" {
			return forge.ErrPublicationConflict
		}
	default:
		return forge.ErrPublicationConflict
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.issuePolicyLocked(job); err != nil {
		return err
	}
	current := e.find(job.ID)
	if current == nil || current.Status != "publishing" || e.active[job.ID] == nil ||
		e.fault != nil || e.db.needsReview() || current.JournalDigest != proof.Digest ||
		e.db.Proofs[job.ID] != proof || e.db.Bindings[job.ID] != job.binding {
		return forge.ErrPublicationConflict
	}
	return nil
}

func issueStopReason(err error, a *AttemptRecord) error {
	switch {
	case errors.Is(err, errIssueDenied):
		return errIssueDenied
	case errors.Is(err, errIssueChanged):
		return errIssueChanged
	case errors.Is(err, errIssuePolicy):
		return errIssuePolicy
	case a != nil && a.Calls > 0:
		if errors.Is(err, errIssueLimited) {
			return fmt.Errorf("%w。本轮已有模型请求，已停止自动重试", errIssueLimited)
		}
		if errors.Is(err, errIssueUnavailable) {
			return errIssueUnavailable
		}
	}
	return nil
}

// Release an obsolete scan key only when a cancellation would also release
// it. The original task retains its history and still consumes today's slot.
func (e *Engine) stopIssue(t *Task, reason error) {
	if errors.Is(reason, errIssueChanged) && !t.ReservedPR && t.JournalDigest == "" {
		cancelled := *t
		cancelled.Status = "cancelled"
		if !e.holdsTaskKey(&cancelled) {
			msg := reason.Error() + "。未产生模型费用，恢复授权后可重新扫描"
			t.Error = msg
			t.move("cancelled", msg)
			return
		}
	}
	t.fail(reason.Error())
}

// A ready publication may go back to human review. Never pass adapter
// diagnostics or retry hints into a subsequent automatic attempt.
type issuePublicationStop struct {
	proof  forge.PublicationProof
	reason string
}

func (s *issuePublicationStop) Error() string { return s.reason }

func stopIssuePublication(proof forge.PublicationProof, err error) error {
	reason := "暂时无法核对 GitHub Issue"
	switch {
	case errors.Is(err, errIssueChanged):
		reason = "GitHub Issue 已关闭、失去授权或需求有变"
	case errors.Is(err, errIssueDenied):
		reason = "没有读取 GitHub Issue 的权限"
	case errors.Is(err, errIssuePolicy):
		reason = "Issue 来源或当前授权策略不符合发布条件"
	case errors.Is(err, errIssueLimited):
		reason = errIssueLimited.Error()
	}
	return &issuePublicationStop{proof: proof, reason: reason}
}

// Called under the completion lock. Return only the exact unsent patch to
// approval. A ref checkpoint may already represent a successful remote write.
func (e *Engine) withdrawIssueApproval(job Task, t *Task, stop *issuePublicationStop) bool {
	p, ok := e.db.Pending[job.ID]
	a := e.openAttempt(job.ID)
	if !ok || e.db.Mode != "live" || e.fault != nil || e.db.needsReview() ||
		job.Source != "issue" || t.Source != job.Source || t.ID != job.ID || t.Attempt != job.Attempt ||
		t.Status != "running" && t.Status != "publishing" || t.ApprovalID != "" ||
		a == nil || a.Attempt != job.Attempt || a.Status != t.Status ||
		a.Replay && job.JournalDigest != t.JournalDigest || !a.Replay && t.Status != "publishing" ||
		stop.proof != (forge.PublicationProof{Stage: "ready", Digest: t.JournalDigest}) ||
		e.db.Proofs[t.ID] != stop.proof || digest(p) != t.JournalDigest ||
		e.db.Bindings[t.ID] != job.binding || !job.binding.admits(p, stop.proof) {
		return false
	}
	old, record := *t, *a
	t.Logs = slices.Clone(t.Logs)
	delete(e.db.Proofs, t.ID)
	t.Next = time.Time{}
	t.ApprovalID = digest([]any{"issue.review", t.ID, t.JournalDigest, t.Attempt, now()})
	t.move("awaiting_approval", stop.reason+"。已撤回发布授权，请核对后重新审批或退回补丁")
	e.finishAttempt(t, stop, false)
	if e.save() != nil {
		*t, *a = old, record
		e.db.Proofs[t.ID] = stop.proof
		return false
	}
	return true
}
