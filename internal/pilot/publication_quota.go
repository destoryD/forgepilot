package pilot

import (
	"errors"

	"forgepilot/internal/forge"
)

// The task and the quota counter must be from the same UTC day.
func (e *Engine) newPRLimitReached(t *Task) bool {
	return e.db.PRs >= e.cfg.PRs && e.needsNewPRSlot(t)
}

// A sealed create checkpoint can only read the original receipt. After
// UTC rollover it has neither a local PR number nor today's reservation.
// A ready or ref checkpoint, however, can still send the create request.
func (e *Engine) needsNewPRSlot(t *Task) bool {
	if t.Number != 0 || t.ReservedPR {
		return false
	}
	q := e.db.Proofs[t.ID]
	if e.db.Mode != "live" || q.Stage != "create" {
		return true
	}
	p, ok := e.db.Pending[t.ID]
	readOnly := ok && t.ApprovalID == "" && t.Head == "" && t.PR == "" &&
		q.Digest == t.JournalDigest && p.ExpectedPR == 0 && p.Repo == t.Repo &&
		p.Base == t.Base && p.Branch == t.Branch && e.db.Bindings[t.ID].admits(p, q) && q.Validate(p) == nil
	return !readOnly
}

var errNewPRLimit = errors.New("今日新 PR 额度已用完")

// Only a matching, unsent new PR may wait without spending a replay attempt.
// Ref and later checkpoints can already represent a remote write.
func (e *Engine) unsentNewPR(job Task, current *Task, a *AttemptRecord) bool {
	if current.Status != "running" || current.Attempt < 1 || a == nil || !a.Replay || a.Attempt != job.Attempt ||
		a.Status != "running" || a.Calls != 0 || a.Cost != 0 || a.Estimated {
		return false
	}
	p, ok := e.db.Pending[job.ID]
	proof := e.db.Proofs[job.ID]
	return ok && e.db.Mode == "live" && e.fault == nil && !e.db.needsReview() &&
		job.Number == 0 && current.Number == 0 && p.ExpectedPR == 0 && !current.ReservedPR &&
		current.ApprovalID == "" && current.Attempt == job.Attempt && current.JournalDigest == job.JournalDigest &&
		proof == (forge.PublicationProof{Stage: "ready", Digest: job.JournalDigest}) &&
		e.db.Bindings[job.ID] == job.binding && job.binding.admits(p, proof) && digest(p) == job.JournalDigest
}

// Capture the persisted limit before UTC rollover clears reservations.
// A restore, an interrupted paid call or an uncertain publication follows
// normal recovery rules. We only requeue tasks still running after settlement.
func (e *Engine) interruptedQuotaWaits() map[string]bool {
	if e.db.Schema != stateSchema || e.db.Mode != "live" || e.db.needsReview() || e.db.PRs < e.cfg.PRs {
		return nil
	}
	waiting := make(map[string]bool)
	for _, t := range e.db.Tasks {
		if t.Status == "running" && e.newPRLimitReached(t) && e.unsentNewPR(*t, t, e.openAttempt(t.ID)) {
			waiting[t.ID] = true
		}
	}
	return waiting
}
