package pilot

import (
	"errors"
	"slices"
)

// No raw keys, titles, descriptions, labels or credentials. The request
// digest binds all normalized items and the explicit duplicate policy.
type bulkReceipt struct {
	Key     string         `json:"key_digest"`
	Request string         `json:"request_digest"`
	Result  BulkTaskResult `json:"result"`
}

func keepBulkReceipt(receipt bulkReceipt, prior []bulkReceipt) []bulkReceipt {
	return append([]bulkReceipt{receipt}, prior[:min(maxBulkReceipts-1, len(prior))]...)
}

func (e *Engine) replayBulk(receipt bulkReceipt, items []BulkTaskItem) (BulkTaskResult, error) {
	res := receipt.Result
	if len(res.Items) != len(items) {
		return BulkTaskResult{}, ErrBulkUnavailable
	}
	// Verify each returned task against the authorized request, even on a
	// replay of a restored backup. Never expose an unrelated task ID.
	want := make(map[string]int, len(items))
	for i, row := range res.Items {
		if row.Status != "repeated" {
			want[row.TaskID] = i
		}
	}
	for _, t := range e.db.Tasks {
		if i, ok := want[t.ID]; ok {
			if t.Repo != items[i].Repo || t.Key != bulkManualKey(items[i]) || t.Source != "manual" {
				return BulkTaskResult{}, ErrBulkUnavailable
			}
			delete(want, t.ID)
		}
	}
	if len(want) != 0 {
		return BulkTaskResult{}, ErrBulkUnavailable
	}
	res.Replayed = true
	res.Items = slices.Clone(res.Items)
	return res, nil
}

// Both startup and offline state verification call this validator. Existing
// v3 snapshots without the optional registry remain valid.
func (s *State) validateBulkReceipts() error {
	if len(s.BulkReceipts) == 0 {
		return nil
	}
	invalid := errors.New("inconsistent bulk task receipt")
	if len(s.BulkReceipts) > maxBulkReceipts {
		return invalid
	}
	tasks := make(map[string]*Task, len(s.Tasks))
	for _, t := range s.Tasks {
		tasks[t.ID] = t
	}
	keys := make(map[string]bool)
	batches := make(map[string]bool)
	for _, receipt := range s.BulkReceipts {
		r := receipt.Result
		if !accessDigest.MatchString(receipt.Key) || !accessDigest.MatchString(receipt.Request) ||
			!accessID.MatchString(r.BatchID) || keys[receipt.Key] || batches[r.BatchID] ||
			!r.Ready || r.Replayed || r.Error != "" || r.PreviewID != "" ||
			len(r.Items) < 1 || len(r.Items) > maxBulkTasks || r.Created < 1 || r.Created != r.Creatable ||
			r.Created > r.Remaining || r.Created+r.Skipped != len(r.Items) {
			return invalid
		}
		keys[receipt.Key], batches[r.BatchID] = true, true
		created := 0
		distinct := make(map[string]bool, len(r.Items))
		for i, row := range r.Items {
			t := tasks[row.TaskID]
			if t == nil || t.Source != "manual" || row.Index != i+1 || row.Error != "" ||
				!row.TaskEstimate.validReceipt() {
				return invalid
			}
			if row.Status != "created" && row.TaskEstimate != (TaskEstimate{}) {
				return invalid
			}
			if row.Status == "repeated" {
				if row.DuplicateOf < 1 || row.DuplicateOf > i || r.Items[row.DuplicateOf-1].Status == "repeated" || r.Items[row.DuplicateOf-1].TaskID != t.ID {
					return invalid
				}
				continue
			}
			if distinct[t.ID] || row.DuplicateOf != 0 {
				return invalid
			}
			distinct[t.ID] = true
			switch row.Status {
			case "created":
				if t.ID != digest([]any{"tasks.bulk", r.BatchID, i})[:16] || t.Key != bulkManualKey(BulkTaskItem{Repo: t.Repo, Title: t.Title}) {
					return invalid
				}
				created++
			case "existing":
			default:
				return invalid
			}
		}
		if created != r.Created {
			return invalid
		}
	}
	return nil
}

// The frozen quote is advisory. Never resolve it against today's settings
// when verifying an old receipt. Pre-complexity receipts had no route caps.
func (q TaskEstimate) validReceipt() bool {
	if q.Route < 0 || q.Route > maxModelRoutes || !validCost(q.AttemptUSD) ||
		q.Complexity != "" && !slices.Contains(modelComplexities, q.Complexity) {
		return false
	}
	if q.MaxAttemptUSD == 0 {
		return q.MatchedRoute == 0 && !q.Blocked
	}
	if q.Complexity == "" || !validCost(q.MaxAttemptUSD) || q.MaxAttemptUSD > 1e9 ||
		q.Blocked != (q.AttemptUSD > q.MaxAttemptUSD) {
		return false
	}
	if q.MatchedRoute == 0 {
		return q.Route > 0 && !q.Blocked
	}
	return q.Route == 0 && q.MatchedRoute > 0 && q.MatchedRoute <= maxModelRoutes
}
