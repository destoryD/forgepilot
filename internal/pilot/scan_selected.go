package pilot

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type ScanSelectionRequest struct {
	Repo           string `json:"repo"`
	Source         string `json:"source"`
	PreviewID      string `json:"preview_id"`
	Indices        []int  `json:"indices"`
	IdempotencyKey string `json:"idempotency_key"`
}

type ScanSelectionResult struct {
	BatchID  string   `json:"batch_id"`
	TaskIDs  []string `json:"task_ids"`
	Created  int      `json:"created"`
	Replayed bool     `json:"replayed"`
}

// The same note may still be present after its enclosing code changed.
// Capture content once per referenced file, including the absence of a test.
type scanEvidence struct {
	Head, CIBase string
	Files        map[string]string
}

func (s *scanEvidence) capture(files map[string]string, found []candidate) {
	s.Files = map[string]string{}
	for _, x := range found {
		for _, name := range x.files {
			if _, ok := s.Files[name]; ok {
				continue
			}
			body, present := files[name]
			if present {
				s.Files[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			} else {
				s.Files[name] = "absent"
			}
		}
	}
}

// A quote must not expose reusable hashes of hidden titles or source code.
// Restart invalidates outstanding quotes but not committed receipts.
func (e *Engine) signScanQuote(actor AccessEntry, day, revision, inputs string, out ScanPreview) string {
	mac := hmac.New(sha256.New, e.scanPreviewKey[:])
	mac.Write([]byte(digest([]any{"scan.selected", actor.ID, actor.Role, actor.Scope, actor.Repositories, day, revision, inputs, out})))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

func (e *Engine) scanAccessLocked(actor AccessEntry, repo string) (AccessEntry, error) {
	a, ok := e.currentActorLocked(actor)
	if !ok || a.Role != "admin" && a.Role != "operator" || !actor.AllowsRepo(repo) || !a.AllowsRepo(repo) {
		return AccessEntry{}, ErrBulkForbidden
	}
	if e.fault != nil {
		return AccessEntry{}, ErrBulkUnavailable
	}
	if e.db.needsReview() {
		return AccessEntry{}, ErrRestoreRequired
	}
	return a, nil
}

func (r scanReceipt) result(replayed bool) ScanSelectionResult {
	return ScanSelectionResult{BatchID: r.BatchID, TaskIDs: r.TaskIDs, Created: len(r.TaskIDs), Replayed: replayed}
}

var errScanStale = errors.New("候选、仓库内容或准入条件已变化，请重新预览并选择")

// SelectScan accepts only one-based indices from a full preview. The client
// never supplies a task description, file path, issue number or branch.
func (e *Engine) SelectScan(ctx context.Context, actor AccessEntry, p ScanSelectionRequest) (ScanSelectionResult, error) {
	var empty ScanSelectionResult
	if strings.TrimSpace(p.Repo) == "" || !accessDigest.MatchString(p.PreviewID) || !bulkKey.MatchString(p.IdempotencyKey) ||
		len(p.Indices) == 0 || len(p.Indices) > maxScanReceiptTasks {
		return empty, ErrBulkFormat
	}
	rows := slices.Clone(p.Indices)
	slices.Sort(rows)
	for i, index := range rows {
		if index < 1 || index > maxScanReceiptTasks || i > 0 && rows[i-1] == index {
			return empty, ErrBulkFormat
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	body := digest([]any{p.Repo, p.Source, p.PreviewID, rows})
	key := digest([]string{"scan.selected", actor.ID, p.IdempotencyKey})

	e.mu.Lock()
	if _, err := e.scanAccessLocked(actor, p.Repo); err != nil {
		e.mu.Unlock()
		return empty, err
	}
	// A successful retry must not contact the provider or consume quota.
	prior, found, err := e.replayScanLocked(key, body, p.Repo, p.Source)
	if err != nil || found {
		e.mu.Unlock()
		if err != nil {
			return empty, err
		}
		return prior.result(true), nil
	}
	if !e.scanning.TryLock() {
		e.mu.Unlock()
		return empty, ErrScanBusy
	}
	cfg, revision := e.cfg, e.revision()
	e.mu.Unlock()
	defer e.scanning.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Workflow.effective().ScanTimeout)*time.Second)
	defer cancel()
	q, err := e.readScanQuote(ctx, cfg, revision, p.Repo, p.Source)
	if err != nil {
		return empty, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	a, err := e.scanAccessLocked(actor, p.Repo)
	if err != nil {
		return empty, err
	}
	day := now().Format(time.DateOnly)
	v, err := e.classifyScanLocked(ctx, a, q, revision, day)
	if err != nil {
		return empty, err
	}
	if !hmac.Equal([]byte(p.PreviewID), []byte(v.PreviewID)) {
		return empty, errScanStale
	}
	for _, index := range rows {
		if index > len(v.Items) || !v.Items[index-1].Selectable {
			return empty, errScanStale
		}
	}
	r, ok := cfg.repo(p.Repo)
	if !ok {
		return empty, errScanStale
	}
	return e.commitSelectionLocked(ctx, a, r, q, rows, day, key, body)
}

func (e *Engine) commitSelectionLocked(ctx context.Context, a AccessEntry, r Repo, q scanQuote, rows []int, day, key, body string) (ScanSelectionResult, error) {
	var empty ScanSelectionResult
	var id [12]byte
	rand.Read(id[:])
	receipt := scanReceipt{Key: key, Request: body, BatchID: fmt.Sprintf("%x", id), TaskIDs: make([]string, len(rows))}
	used := make(map[string]bool, len(rows))
	tasks := make([]*Task, 0, len(rows)+len(e.db.Tasks))
	ts := now()
	for i, row := range rows {
		x, k := q.batch[row-1], q.keys[row-1]
		if x.source == "issue" {
			x.title = clip(x.title, 220)
		}
		tid := scanTaskID(receipt, i, x.repo, x.source, k)
		if used[tid] {
			return empty, ErrBulkUnavailable
		}
		used[tid] = true
		t := e.queuedCandidate(x, r, k, tid, ts)
		if e.hideTaskContent(t, nil) || !receipt.matches(i, t) {
			return empty, errScanStale
		}
		receipt.TaskIDs[i] = tid
		tasks = append(tasks, t)
	}
	for _, t := range e.db.Tasks {
		if used[t.ID] {
			return empty, ErrBulkUnavailable
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	e.day()
	if e.db.Day != day || len(rows) > e.cfg.Daily-e.db.Today {
		return empty, errScanStale
	}

	// claim consumes from the tail. Preserve scan order and the priority
	// of all previously queued work, independent of the click order.
	slices.Reverse(tasks)
	oldTasks, oldReceipts, oldScan := e.db.Tasks, e.db.ScanReceipts, e.db.Scan
	e.db.Tasks = append(tasks, oldTasks...)
	e.db.Today += len(rows)
	e.db.Scan = fmt.Sprintf("%s · 已选择 %d 项入队", ts.Format("15:04 UTC"), len(rows))
	e.db.ScanReceipts = keepScanReceipt(receipt, oldReceipts)
	if err := e.saveAccess(e.accessCopy(), a, "scan.selected", receipt.BatchID); err != nil {
		e.db.Tasks, e.db.ScanReceipts, e.db.Scan = oldTasks, oldReceipts, oldScan
		e.db.Today -= len(rows)
		return empty, ErrBulkUnavailable
	}
	return receipt.result(false), nil
}
