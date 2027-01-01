package pilot

import (
	"errors"
	"io"
	"slices"
)

const unverifiedReviewStop = "本轮已有复核调用，但无法核实派发时的设置或完整调用记录。已停止自动执行，请核对变更和费用后手动重试。"

// CheckReviewCompletion detects snapshots an older controller might
// requeue after a reviewer returned successfully. Only startup can resolve
// the dispatch's actual role set. Keep in sync with has_review_completion.
func CheckReviewCompletion(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errors.New("unreadable state or mode mismatch")
	}
	if err := e.validateState(); err != nil {
		return err
	}
	inflight := make(map[string]bool)
	for _, c := range e.db.Inflight {
		inflight[c.TaskID] = true
	}
	for _, t := range e.db.Tasks {
		if _, pending := e.db.Pending[t.ID]; t.Status != "reviewing" || pending || inflight[t.ID] {
			continue
		}
		if reviewCompletionCandidate(t, e.openAttempt(t.ID)) {
			return nil
		}
	}
	return errors.New("no interrupted review requiring completion checks")
}

// This is only a candidate for recovery. An offline image check has no
// dispatch configuration, so it cannot know how many roles were required.
// The summary may already be visible to a concurrent save between the
// publication preflight and finalizing a failed attempt. It is not a journal.
func reviewCompletionCandidate(t *Task, a *AttemptRecord) bool {
	if t.Status != "reviewing" || a == nil || !a.Finished.IsZero() || a.Status != "reviewing" ||
		a.Attempt != t.Attempt || a.Replay || a.Simulated || a.Failure != "" ||
		a.Decision != "" || a.Calls <= 0 || a.Calls > len(t.Calls) || interruptedReviewRejected(t, a) {
		return false
	}
	return t.hasSuccessfulReview(t.Calls[len(t.Calls)-a.Calls:])
}

func (t *Task) hasSuccessfulReview(calls []CallRecord) bool {
	return slices.ContainsFunc(calls, func(c CallRecord) bool {
		return c.Attempt == t.Attempt && c.Stage == "review" && c.Status == "ok"
	})
}

// Never authorize a publication from receipts. Resolve the exact dispatch
// version before checking the role set. When history has expired, requiring
// manual review prevents duplicate charges without inferring a verdict.
func (e *Engine) stopAfterReviewCalls(t *Task, a *AttemptRecord) bool {
	if _, pending := e.db.Pending[t.ID]; pending || !reviewCompletionCandidate(t, a) {
		return false
	}
	calls, _ := a.takeCalls(t.Calls)
	cfg, known := e.reviewDispatchConfig(a.SettingsAtClaim)
	if len(calls) == 0 || !known {
		a.Failure = "复核中断，无法核实原设置或调用明细"
		t.fail(unverifiedReviewStop)
		return true
	}
	job := *t
	job.ReviewSource = a.ReviewSource
	if !allRoleCallsSettled(cfg.chargeableRoles(&job), calls) {
		return false
	}
	a.Failure = "复核通过后发布登记前中断"
	t.fail(errUnpublishedReview.Error())
	return true
}

// Route overrides can change the provider and model but cannot add
// or remove roles, change conditions, or enable fallback.
func (e *Engine) reviewDispatchConfig(ref attemptSettings) (Config, bool) {
	if ref.Version == e.db.Settings.Version {
		return e.cfg, ref.Revision != "" && ref.Revision == e.revision()
	}
	cfg, version, err := e.rollbackTarget(ref.Revision)
	return cfg, err == nil && version == ref.Version
}

// Parallel calls may finish out of order. A failed primary counts only
// when followed by a successful fallback for that same role.
func allRoleCallsSettled(roles []role, calls []CallRecord) bool {
	pending := make(map[string]role, len(roles))
	for _, r := range roles {
		pending[r.name] = r
	}
	fallback := make(map[string]bool)
	for _, c := range calls {
		r, ok := pending[c.Name]
		if !ok || c.Stage != r.stage || c.Fallback != fallback[c.Name] || bool(c.ReviewRejected) {
			return false
		}
		if c.Status == "ok" {
			delete(pending, c.Name)
		} else if c.Status == "failed" && !c.Fallback && r.profile.Fallback != nil {
			fallback[c.Name] = true
		} else {
			return false
		}
	}
	return len(pending) == 0
}
