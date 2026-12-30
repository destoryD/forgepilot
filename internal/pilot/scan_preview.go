package pilot

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

type ScanPreview struct {
	Repo       string            `json:"repo"`
	Source     string            `json:"source"`
	Mode       string            `json:"mode"`
	Items      []ScanPreviewItem `json:"items"`
	Eligible   int               `json:"eligible"`
	Duplicates int               `json:"duplicates"`
	Limited    int               `json:"limited"`
	Truncated  bool              `json:"truncated"`
	ScanLimit  int               `json:"scan_limit"`
	Remaining  int               `json:"remaining"`
}

type ScanPreviewItem struct {
	Source      string `json:"source"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	IssueNumber int    `json:"issue_number,omitempty"`
}

var errScanChanged = errors.New("扫描设置已变更，请重新预览")

func (e *Engine) checkPreviewLocked(ctx context.Context, revision string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.db.needsReview() {
		return ErrRestoreRequired
	}
	if e.revision() != revision {
		return errScanChanged
	}
	return nil
}

// Only a preview can yield the scan mutex. A single automatic reader can
// request it under e.mu, then wait outside the lock for all I/O to stop.
type previewRead struct {
	cancel  context.CancelFunc
	done    chan struct{}
	handoff bool
}

func (e *Engine) finishPreview() {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.previewRead
	e.previewRead = nil
	if !p.handoff {
		e.scanning.Unlock()
	}
	close(p.done)
}

func (e *Engine) acquireAutomaticScan(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	if e.scanning.TryLock() {
		e.mu.Unlock()
		return nil
	}
	p := e.previewRead
	if p == nil || p.handoff {
		e.mu.Unlock()
		return errScanBusy
	}
	p.handoff = true
	timeout := e.cfg.Workflow.effective().ScanTimeout
	e.mu.Unlock()

	p.cancel()
	wait, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	select {
	case <-p.done:
		// finishPreview left the mutex locked for this scan alone.
		if err := ctx.Err(); err != nil {
			e.scanning.Unlock()
			return err
		}
		return nil
	case <-wait.Done():
		e.mu.Lock()
		if e.previewRead == p {
			p.handoff = false
		} else {
			// The preview finished concurrently and already handed off.
			e.scanning.Unlock()
		}
		e.mu.Unlock()
		return wait.Err()
	}
}

// PreviewScan reads a fresh batch without advancing the UTC day, taking
// quota or updating scan history. A later scan must discover candidates anew.
func (e *Engine) PreviewScan(ctx context.Context, repo, source string) (ScanPreview, error) {
	if repo == "" {
		return ScanPreview{}, errors.New("请选择已启用的仓库")
	}
	e.mu.Lock()
	if !e.scanning.TryLock() {
		e.mu.Unlock()
		return ScanPreview{}, errScanBusy
	}
	cfg, revision, blocked := e.cfg, e.revision(), e.db.needsReview()
	limits := cfg.Workflow.effective()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(limits.ScanTimeout)*time.Second)
	e.previewRead = &previewRead{cancel: cancel, done: make(chan struct{})}
	e.mu.Unlock()
	defer e.finishPreview()
	defer cancel()
	if blocked {
		return ScanPreview{}, ErrRestoreRequired
	}
	kinds, err := cfg.scanKinds(source, repo)
	if err != nil {
		return ScanPreview{}, err
	}
	r, _ := cfg.repo(repo)
	if err := ctx.Err(); err != nil {
		return ScanPreview{}, err
	}
	batch, failed, _ := e.readScanBatch(ctx, cfg, r, kinds, revision)
	if err := ctx.Err(); err != nil {
		return ScanPreview{}, err
	}
	if len(failed) != 0 {
		return ScanPreview{}, errors.Join(failed...)
	}

	const displayLimit = 100
	out := ScanPreview{
		Repo: repo, Source: source, Mode: cfg.Mode, ScanLimit: int(limits.ScanLimit), Remaining: cfg.Daily,
		Items: make([]ScanPreviewItem, 0, min(displayLimit, len(batch))), Truncated: len(batch) > displayLimit,
	}
	// Hash and sanitize untrusted text before locking the scheduler. Bound
	// the membership set by this batch, not the volume's entire history.
	keys := make([]string, len(batch))
	seen := make(map[string]bool, len(batch))
	for i, x := range batch {
		if err := ctx.Err(); err != nil {
			return ScanPreview{}, err
		}
		if x.repo != repo || !x.pathsAllowed(r) {
			return ScanPreview{}, errTaskPathScope
		}
		keys[i] = x.taskKey()
		seen[keys[i]] = false
		if i < displayLimit {
			item := ScanPreviewItem{Source: x.source, Title: e.previewTitle(r, x)}
			if x.source == "issue" {
				item.IssueNumber, _ = strconv.Atoi(x.key)
			}
			out.Items = append(out.Items, item)
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkPreviewLocked(ctx, revision); err != nil {
		return ScanPreview{}, err
	}
	if e.db.Day == now().Format(time.DateOnly) {
		out.Remaining = max(0, cfg.Daily-e.db.Today)
	}
	for _, t := range e.db.Tasks {
		if _, found := seen[t.Key]; found && t.Repo == repo && e.holdsTaskKey(t) {
			seen[t.Key] = true
		}
	}
	for i, key := range keys {
		var status string
		switch {
		case seen[key]:
			status = "duplicate"
			out.Duplicates++
		case out.Eligible >= out.Remaining || out.ScanLimit > 0 && out.Eligible >= out.ScanLimit:
			status = "limit"
			out.Limited++
		default:
			status = "eligible"
			out.Eligible++
		}
		seen[key] = true
		if i < len(out.Items) {
			out.Items[i].Status = status
		}
	}
	if err := ctx.Err(); err != nil {
		return ScanPreview{}, err
	}
	return out, nil
}

func (e *Engine) previewTitle(r Repo, x candidate) string {
	// Tagged notes keep their full text in the discovery key even when the
	// task title is clipped. Never return a prefix of a recognized secret.
	if namesExcludedPath(r, x.title) || namesExcludedPath(r, x.description) || namesExcludedPath(r, x.key) ||
		publicText(e.redactCredential(x.key)) == privateText || publicText(e.redactCredential(x.title)) == privateText {
		return privateText
	}
	if x.source == "missing_doc" {
		return "为导出的 Go 声明补充文档注释"
	}
	title := strings.Join(strings.Fields(x.title), " ")
	return strings.Clone(clip(publicText(e.redactCredential(title)), 220))
}
