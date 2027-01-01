package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

var errRepairPolicy = errors.New("仓库或返修策略已变更，自动返修已停止，请人工核对")

const unexplainedCIReason = "CI 失败检查缺少可用诊断正文，或仅报告 startup_failure，已按策略停止自动返修，请人工核对"

var errUnexplainedCI = errors.New(unexplainedCIReason)

type repairObservation struct {
	status forge.Status
}

// The leading state determines how feedback is described. A manual rule
// on any other simultaneous feedback must still stop automatic repair.
func (p RepoPolicy) manualUnexplained(s forge.Status) bool {
	return p.ManualUnexplainedCI && s.CIUnexplained && (s.State == "failed" || s.Failed)
}

func (p RepoPolicy) manualFeedback(s forge.Status) bool {
	return p.manualUnexplained(s) || p.manual(s.State) || s.Failed && p.ManualCI || s.ChangesRequested && p.ManualReview ||
		(s.Conflict || s.MergeabilityUnknown) && p.ManualConflict
}

// Called before registering each paid intent and before saving a proposal.
// Dispatch and current policies both apply. An explicit one-shot operator
// retry permits manual handling but never overrides the repository boundary.
func (e *Engine) repairPolicyLocked(t Task) error {
	if t.repairCheck == nil {
		return nil
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || e.disabled(t.Repo) || r.Base != t.Base {
		return errRepairPolicy
	}
	s := t.repairCheck.status
	if !t.ManualRepair {
		dispatched, current := t.dispatch.effectivePolicy(t.Repo), e.cfg.effectivePolicy(t.Repo)
		if dispatched.manualUnexplained(s) || current.manualUnexplained(s) {
			return errUnexplainedCI
		}
		if dispatched.manualFeedback(s) || current.manualFeedback(s) {
			return errRepairPolicy
		}
	}
	return nil
}

// A worker can wait for a model slot after the initial check. Avoid using
// an obsolete proposal or revising the shared prompts of parallel roles.
func (e *Engine) confirmWaitedRepair(ctx context.Context, t Task) error {
	r, ok := t.dispatch.repo(t.Repo)
	if !ok {
		return errRepairPolicy
	}
	sub, stop := context.WithTimeout(ctx, time.Duration(t.dispatch.Workflow.effective().PollTimeout)*time.Second)
	defer stop()
	fresh, err := e.statusForPaths(sub, r, t.Number)
	if retryAt := githubRetryAt(err); !retryAt.IsZero() {
		return &forge.RateLimitError{RetryAt: retryAt}
	}
	if err == nil && sub.Err() == nil && fresh.CIUnexplained && !t.ManualRepair &&
		t.binding.matches(fresh) && fresh.HeadSHA == t.Head && fresh.HeadRef == t.Branch && fresh.BaseRef == t.Base {
		// A diagnostic may disappear while waiting for a seat or retry.
		// Stop this attempt permanently instead of requeueing a paid repair.
		e.mu.Lock()
		manual := t.dispatch.effectivePolicy(t.Repo).manualUnexplained(fresh) || e.cfg.effectivePolicy(t.Repo).manualUnexplained(fresh)
		e.mu.Unlock()
		if manual {
			return errUnexplainedCI
		}
	}
	if err != nil || sub.Err() != nil || fresh != t.repairCheck.status {
		return errors.New("等待模型期间 PR 状态或反馈已变动或无法确认，本次调用已停止")
	}
	return nil
}

// The original poll is not authority to spend money after a queue delay.
// This pass does not apply to a pre-existing publication journal, which has
// its own recovery rules and never runs the model.
func (e *Engine) recheckRepair(ctx context.Context, t *Task, r Repo, baseSHA string, res *result) error {
	sub, cancel := context.WithTimeout(ctx, time.Duration(t.dispatch.Workflow.effective().PollTimeout)*time.Second)
	defer cancel()
	s, err := e.statusForPaths(sub, r, t.Number)
	if retryAt := githubRetryAt(err); !retryAt.IsZero() {
		return &forge.RateLimitError{RetryAt: retryAt}
	}
	if err != nil || sub.Err() != nil {
		return errors.New("返修前无法确认最新 PR 状态，未调用模型。请核对网络、限流及 Checks 和 Commit statuses 读取权限，私仓建议使用 GitHub App")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	current := e.find(t.ID)
	if ctx.Err() != nil || current == nil || current.Status == "cancelled" {
		return context.Canceled
	}
	if current.Status != "running" || current.Attempt != t.Attempt || current.Head != t.Head ||
		current.Number != t.Number || e.disabled(t.Repo) || e.hideTaskContent(current, nil) {
		res.permanent = true
		return errRepairPolicy
	}
	if t.Head == "" || t.Head != s.HeadSHA || t.Branch != s.HeadRef || t.Base != s.BaseRef {
		res.permanent = true
		return errors.New("返修前发现原 PR 或分支已更改，未调用模型，请人工核对")
	}
	if e.db.Bindings[t.ID] != t.binding || !t.binding.matches(s) {
		res.permanent = true
		return errPRReplaced
	}
	switch s.State {
	case "merged", "closed":
		res.observed = s.State
		return nil
	case "open":
		if !t.ManualRepair {
			res.observed = "pr_open"
			return nil
		}
	case "failed", "changes_requested", "conflict":
	default:
		return errors.New("返修前无法识别 PR 状态，未调用模型")
	}
	if s.BaseSHA == "" || s.BaseSHA != baseSHA {
		return errors.New("返修前发现基准提交已变化，将重新获取快照")
	}
	t.repairCheck = &repairObservation{status: s}
	if err := e.repairPolicyLocked(*t); err != nil {
		return fmt.Errorf("%w · %s", err, clip(s.Feedback, 1000))
	}
	// Do not change the code/repair role or reservation chosen on claim.
	// Keep local test and model failures, replace superseded PR feedback.
	if s.State != "open" && t.Feedback != "" {
		latest := s.State + ": " + s.Feedback
		if t.retryingReview() {
			// A human or model reviewer may quote the remote diagnostic.
			// Keep both complete on the worker copy only. The next retry
			// must fetch a fresh PR signal instead of appending this one.
			latest += "\n" + t.Feedback
			if len(latest) > agent.MaxFeedbackBytes {
				res.permanent = true
				return feedbackOverflow{}
			}
			t.Feedback = latest
		} else {
			kind, _, _ := strings.Cut(t.Feedback, ": ")
			if kind != "failed" && kind != "changes_requested" && kind != "conflict" && !strings.Contains(t.Feedback, s.Feedback) {
				latest += "\n" + t.Feedback
			}
			t.Feedback = clip(latest, 3000)
		}
	}
	return nil
}

// Return to a verified original PR without attributing an unsubmitted
// correction to it. Its own attempt retains the draft and charges. Unknown
// legacy paths must still participate in the task's permission check.
func (t *Task) returnToPublishedPR(status, message string) {
	if len(t.PathInfo.Published) != 0 {
		t.Files = slices.Clone(t.PathInfo.Published)
	}
	t.Diff, t.Feedback, t.Error, t.Summary = "", "", "", message
	t.Next = time.Time{}
	t.move(status, message)
}

func (e *Engine) finishRepairObservation(t *Task, state string) {
	if a := e.openAttempt(t.ID); a != nil {
		a.PRRechecked = true
	}
	switch state {
	case "merged":
		t.returnToPublishedPR("merged", "返修前确认 PR 已合并，未调用模型")
	case "closed":
		t.returnToPublishedPR("closed", "返修前确认 PR 已关闭，未调用模型")
	default:
		t.returnToPublishedPR("pr_open", "当前提交已无返修信号，继续跟踪原 PR，未调用模型")
	}
}
