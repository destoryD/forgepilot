package pilot

import (
	"errors"
	"io"
	"slices"

	"forgepilot/internal/agent"
)

// An unpaid interruption can reuse an attempt number. Only a rejection
// among the open dispatch's own settled calls can stop recovery.
func interruptedReviewRejected(t *Task, a *AttemptRecord) bool {
	if t.Status != "reviewing" || a == nil || a.Status != "reviewing" || !a.Finished.IsZero() ||
		a.Attempt != t.Attempt || a.Calls <= 0 || a.Calls > len(t.Calls) {
		return false
	}
	return slices.ContainsFunc(t.Calls[len(t.Calls)-a.Calls:], func(c CallRecord) bool {
		return c.Attempt == t.Attempt && bool(c.ReviewRejected)
	})
}

// CheckReviewFeedback verifies a snapshot that an older live controller
// could read but resume with incomplete review instructions. Keep the
// selection in sync with has_review_feedback in scripts/maintenance.py.
func CheckReviewFeedback(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errors.New("unreadable state or mode mismatch")
	}
	if err := e.validateState(); err != nil {
		return err
	}
	found := false
	for _, t := range e.db.Tasks {
		if _, replay := e.db.Pending[t.ID]; replay {
			continue
		}
		switch t.Status {
		case "queued", "running", "testing", "reviewing", "failed", "cancelled":
		default:
			continue
		}
		if len(t.Feedback) > agent.MaxFeedbackBytes {
			return errors.New("review feedback exceeds the supported limit")
		}
		// Old model requests clipped even after the call history rolled off.
		// A manual retry could also use only the bounded error summary.
		if len(t.Feedback) > 4096 || interruptedReviewRejected(t, e.openAttempt(t.ID)) ||
			len(t.Feedback) > 1500 && slices.ContainsFunc(t.Calls, func(c CallRecord) bool { return bool(c.ReviewRejected) }) {
			found = true
		}
	}
	if !found {
		return errors.New("no review feedback requiring recovery")
	}
	return nil
}
