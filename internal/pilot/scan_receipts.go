package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"forgepilot/internal/forge"
)

const (
	maxScanReceipts     = 128
	maxScanReceiptTasks = 100
)

// A receipt is evidence of a completed admission, never authority to scan
// again. Keep only digests and IDs, even when the request named private files.
type scanReceipt struct {
	Key     string   `json:"key_digest"`
	Request string   `json:"request_digest"`
	BatchID string   `json:"batch_id"`
	TaskIDs []string `json:"task_ids"`
}

type scanReceipts []scanReceipt

var errScanReceipt = errors.New("invalid scan selection receipt")

func (s *scanReceipts) UnmarshalJSON(raw []byte) error {
	var rows []scanReceipt
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&rows) != nil || len(rows) < 1 || len(rows) > maxScanReceipts {
		return errScanReceipt
	}
	*s = rows
	return nil
}

func keepScanReceipt(receipt scanReceipt, prior []scanReceipt) []scanReceipt {
	receipt.TaskIDs = slices.Clone(receipt.TaskIDs)
	return append([]scanReceipt{receipt}, prior[:min(maxScanReceipts-1, len(prior))]...)
}

// Allocate all TaskIDs before deriving the first ID. Binding the total as
// well as the ordinal makes truncation of a receipt detectable on restore.
func scanTaskID(r scanReceipt, i int, repo, source, key string) string {
	return digest([]any{"scan.selected", r.BatchID, r.Key, r.Request, len(r.TaskIDs), i, repo, source, key})[:16]
}

func (r scanReceipt) matches(i int, t *Task) bool {
	if t == nil || !forge.ValidTarget(t.Repo, "main") || !accessDigest.MatchString(t.Key) ||
		t.ID != scanTaskID(r, i, t.Repo, t.Source, t.Key) {
		return false
	}
	if t.Source == "issue" {
		x := candidate{repo: t.Repo, source: t.Source, key: strconv.Itoa(t.IssueNumber)}
		return t.IssueNumber > 0 && t.Key == x.taskKey()
	}
	return t.IssueNumber == 0 && (t.Source == "ci" || fileScanner(t.Source))
}

func (s *State) validateScanReceipts() error {
	if s.ScanReceipts == nil {
		return nil // includes schema 10 volumes from before selective admission
	}
	return s.checkScanReceipts(s.ScanReceipts, nil)
}

// Offline validation must not depend on current deployment settings or
// mutable task status. Replay additionally enforces current visibility.
func (s *State) checkScanReceipts(rows []scanReceipt, visible func(*Task) bool) error {
	if s.Schema < 10 || len(rows) < 1 || len(rows) > maxScanReceipts {
		return errScanReceipt
	}
	keys, batches := map[string]bool{}, map[string]bool{}
	tasks := map[string]*Task{}
	for _, r := range rows {
		if !accessDigest.MatchString(r.Key) || keys[r.Key] || !accessDigest.MatchString(r.Request) ||
			!accessID.MatchString(r.BatchID) || batches[r.BatchID] || len(r.TaskIDs) < 1 || len(r.TaskIDs) > maxScanReceiptTasks {
			return errScanReceipt
		}
		keys[r.Key], batches[r.BatchID] = true, true
		for _, id := range r.TaskIDs {
			if _, seen := tasks[id]; seen || len(id) != 16 {
				return errScanReceipt
			}
			tasks[id] = nil
		}
	}
	// Index only referenced IDs, independently of the size of task history.
	for _, t := range s.Tasks {
		if t == nil {
			return errScanReceipt
		}
		if prior, wanted := tasks[t.ID]; wanted {
			if prior != nil {
				return errScanReceipt
			}
			tasks[t.ID] = t
		}
	}
	for _, r := range rows {
		seen := make(map[string]bool, len(r.TaskIDs))
		repo := ""
		for i, id := range r.TaskIDs {
			t := tasks[id]
			if !r.matches(i, t) || seen[t.Key] || i > 0 && t.Repo != repo || visible != nil && !visible(t) {
				return errScanReceipt
			}
			seen[t.Key], repo = true, t.Repo
		}
	}
	return nil
}

// Call with e.mu held, after checking the requesting actor's current grant.
// A missing receipt is distinct from a conflicting or unverifiable receipt.
func (e *Engine) replayScanLocked(key, body, repo, source string) (scanReceipt, bool, error) {
	if len(e.db.ScanReceipts) > maxScanReceipts {
		return scanReceipt{}, false, ErrBulkUnavailable
	}
	var found *scanReceipt
	for i := range e.db.ScanReceipts {
		r := &e.db.ScanReceipts[i]
		if r.Key == key {
			if found != nil {
				return scanReceipt{}, true, ErrBulkUnavailable
			}
			found = r
		}
	}
	if found == nil {
		return scanReceipt{}, false, nil
	}
	if found.Request != body {
		return scanReceipt{}, true, errors.New("该幂等键已用于不同内容，请核对原提交")
	}
	visible := func(t *Task) bool {
		return t.Repo == repo && (source == "" || t.Source == source) && !e.hideTaskContent(t, nil)
	}
	if e.disabled(repo) || e.db.checkScanReceipts([]scanReceipt{*found}, visible) != nil {
		return scanReceipt{}, true, ErrBulkUnavailable
	}
	result := *found
	result.TaskIDs = slices.Clone(result.TaskIDs)
	return result, true, nil
}
