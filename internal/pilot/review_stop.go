package pilot

import (
	"encoding/json"
	"errors"
	"io"
)

// A stop preserves the original phase for a full retry even if a saved
// candidate is archived or the attempt history has expired. It never grants
// permission to retry, to reuse a patch or to publish one.
type reviewStop string

const (
	reviewCapacity reviewStop = "capacity"
	reviewService  reviewStop = "service"
)

var errReviewStop = errors.New("invalid review stop")

func (v *reviewStop) UnmarshalJSON(raw []byte) error {
	var code string
	if json.Unmarshal(raw, &code) != nil || reviewStop(code) != reviewCapacity && reviewStop(code) != reviewService {
		return errReviewStop
	}
	*v = reviewStop(code)
	return nil
}

func (s *State) validReviewStop(t *Task) bool {
	if t.ReviewStop == "" {
		return true
	}
	return (t.ReviewStop == reviewCapacity || t.ReviewStop == reviewService) &&
		s.Mode == "live" && s.Schema >= 10 && t.Status == "failed" && t.Attempt > 0 && t.Error != "" &&
		t.ApprovalID == "" && t.JournalDigest == "" && t.ReviewSource == 0 && !t.ManualRepair
}

// CheckReviewStop is a capability check for maintenance. Old readers may
// ignore an optional field, so simply validating the state is insufficient.
func CheckReviewStop(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errors.New("unreadable state or mode mismatch")
	}
	if err := e.validateState(); err != nil {
		return err
	}
	for _, task := range e.db.Tasks {
		if task.ReviewStop != "" {
			return nil
		}
	}
	return errors.New("no review stop requiring phase preservation")
}
