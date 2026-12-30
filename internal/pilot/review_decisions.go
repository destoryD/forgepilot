package pilot

import (
	"errors"
	"io"
)

var errReviewDecision = errors.New("invalid review decision")

// Only a recorded negative verdict has a marker. Omission also covers
// historical calls whose outcome cannot be recovered from a failed status.
type reviewDecision bool

func (v *reviewDecision) UnmarshalJSON(raw []byte) error {
	if string(raw) != "true" {
		return errReviewDecision
	}
	*v = true
	return nil
}

// CheckReviewDecisions verifies that a maintenance binary understands and
// preserves at least one explicit verdict in a valid live snapshot.
func CheckReviewDecisions(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errReviewDecision
	}
	if err := e.validateState(); err != nil {
		return err
	}
	for _, t := range e.db.Tasks {
		for _, c := range t.Calls {
			if c.ReviewRejected {
				return nil
			}
		}
	}
	return errReviewDecision
}
