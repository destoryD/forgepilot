package pilot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

func pickDiscovery(v ScanPreview, rows ...int) ScanSelectionRequest {
	return ScanSelectionRequest{Repo: v.Repo, Source: v.Source, PreviewID: v.PreviewID, Indices: rows, IdempotencyKey: "only-selected-12345"}
}

func selectionPreview(t *testing.T, e *Engine, source string) ScanPreview {
	t.Helper()
	v, err := e.PreviewScan(t.Context(), e.cfg.Repos[0].Name, source)
	if err != nil || len(v.PreviewID) != 64 {
		t.Fatal(v, err)
	}
	return v
}

func TestSelectScanOrderReplayAndRestart(t *testing.T) {
	e := offline(t)
	ctx, a := t.Context(), AdminEntry()
	v := selectionPreview(t, e, "")
	p := pickDiscovery(v, 3, 1)
	res, err := e.SelectScan(ctx, a, p)
	if err != nil || res.Replayed || res.Created != 2 || len(res.TaskIDs) != 2 || len(e.db.Tasks) != 2 ||
		e.db.Today != 2 || len(e.db.ScanReceipts) != 1 || e.db.Spent != 0 || len(e.db.Access.Audit) != 1 {
		t.Fatal(res, err)
	}
	if !slices.Equal(p.Indices, []int{3, 1}) {
		t.Fatal("mutated request")
	}
	for i, id := range res.TaskIDs {
		task := e.db.Tasks[1-i]
		if task.ID != id || task.Source != v.Items[2*i].Source || task.Status != "queued" || len(task.PathInfo.Origin) == 0 ||
			!slices.Equal(task.PathInfo.Origin, task.Files) || task.Branch != e.cfg.Workflow.branch(id) {
			t.Fatal(task)
		}
	}
	orig := slices.Clone(res.TaskIDs)
	res.TaskIDs[0] = "modified"
	p.Indices = []int{1, 3}
	replay, err := e.SelectScan(ctx, a, p)
	if err != nil || !replay.Replayed || !slices.Equal(replay.TaskIDs, orig) || replay.BatchID != res.BatchID {
		t.Fatal(replay, err)
	}
	after := selectionPreview(t, e, "")
	if after.Duplicates != 2 || after.Eligible != 1 || !after.Items[1].Selectable {
		t.Fatal(after)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	replay, err = x.SelectScan(ctx, a, p)
	if err != nil || !replay.Replayed || !slices.Equal(replay.TaskIDs, orig) || x.db.Today != 2 || len(x.db.Access.Audit) != 1 {
		t.Fatal(replay, err)
	}
	// Old, unspent quotes cannot be presented across a restart.
	if _, err := x.SelectScan(ctx, a, pickDiscovery(after, 2)); err == nil {
		t.Fatal("different request accepted with same key")
	}
	next := pickDiscovery(after, 2)
	next.IdempotencyKey += "2"
	if _, err := x.SelectScan(ctx, a, next); !errors.Is(err, errScanStale) {
		t.Fatal("dead quote admitted", err)
	}
	x.delay = 0
	x.step(ctx)
	x.step(ctx)
	for _, task := range x.db.Tasks {
		if task.Status != "pr_open" || task.Cost != 0 {
			t.Fatal(task.Status)
		}
	}
}

func TestSelectScanPolicyAndStorage(t *testing.T) {
	ctx, a := t.Context(), AdminEntry()
	e := offline(t)
	v := selectionPreview(t, e, "")
	bad := pickDiscovery(v, 1)
	bad.PreviewID = strings.Repeat("0", 64)
	for _, p := range []ScanSelectionRequest{pickDiscovery(v, 1, 1), pickDiscovery(v, 3, 4), pickDiscovery(v), bad} {
		if _, err := e.SelectScan(ctx, a, p); err == nil {
			t.Fatal(p)
		}
	}
	e.cfg.Workflow = &Workflow{ScanLimit: 1}
	if _, err := e.SelectScan(ctx, a, pickDiscovery(v, 1)); !errors.Is(err, errScanStale) {
		t.Fatal(err)
	}
	v = selectionPreview(t, e, "")
	if v.Items[1].Selectable || !v.Items[0].Selectable {
		t.Fatal(v)
	}
	if _, err := e.SelectScan(ctx, a, pickDiscovery(v, 1, 2)); err == nil {
		t.Fatal("partial over-limit request accepted")
	}
	e.cfg.Workflow = nil
	v = selectionPreview(t, e, "")
	previous := e.path
	original, err := os.ReadFile(previous)
	if err != nil {
		t.Fatal(err)
	}
	e.path = filepath.Join(t.TempDir(), "missing", "state.json")
	if _, err := e.SelectScan(ctx, a, pickDiscovery(v, 1, 3)); !errors.Is(err, ErrBulkUnavailable) {
		t.Fatal(err)
	}
	if e.fault == nil || !e.db.Paused || e.db.Today != 0 || e.db.Scan != "" || len(e.db.Tasks) != 0 || len(e.db.ScanReceipts) != 0 ||
		e.db.Access != nil && len(e.db.Access.Audit) != 0 {
		t.Fatal("selection was partially committed")
	}
	current, err := os.ReadFile(previous)
	if err != nil || !slices.Equal(original, current) {
		t.Fatal("volume changed", err)
	}
}

type discoverySource struct {
	*previewForge
	head, ci string
}

func (s *discoverySource) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	s.snapshots++
	return forge.Snapshot{Files: s.files, SHA: s.head}, nil
}
func (s *discoverySource) BaseFailure(context.Context, string, string) (string, string, error) {
	return s.ci, "", nil
}

func TestSelectScanRechecksAllSources(t *testing.T) {
	ctx, a := t.Context(), AdminEntry()
	e, rec := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	rec.issueTitle = strings.Repeat("长标题", 50)
	e.cfg.Scanners = []string{"issue", "todo", "ci"}
	const file = "src/main.txt"
	const body = "// TODO(forgepilot): visible\nother code"
	src := &discoverySource{previewForge: &previewForge{recorder: rec, files: map[string]string{file: body}}, head: "A", ci: "B"}
	e.forge = src
	v := selectionPreview(t, e, "")
	if len(v.Items) != 2 || v.Eligible != 2 {
		t.Fatal(v)
	}
	p := pickDiscovery(v, 1, 2)
	reject := func() {
		t.Helper()
		if _, err := e.SelectScan(ctx, a, p); !errors.Is(err, errScanStale) {
			t.Fatal("drift admitted", err)
		}
		if len(e.db.Tasks) != 1 || len(e.db.ScanReceipts) > 0 || len(rec.requested)+len(rec.publications) != 0 {
			t.Fatal("partial admission")
		}
	}
	src.files[file] = body + " changed"
	reject()
	src.files[file], src.head = body, "A2"
	reject()
	src.head, src.ci = "A", "B2"
	reject()
	src.ci, rec.issueBody = "B", "updated"
	reject()
	rec.issueBody = ""
	rec.issueTitle += "."
	reject()
	rec.issueTitle = strings.TrimSuffix(rec.issueTitle, ".")
	got, err := e.SelectScan(ctx, a, p)
	if err != nil || got.Created != 2 {
		t.Fatal(got, err)
	}
	issue := e.find(got.TaskIDs[0])
	if issue.IssueNumber != 9 || issue.Title != clip("#9 "+rec.issueTitle, 220) || issue.Description != "expected behavior" ||
		issue.Key != e.db.Tasks[2].Key || issue.Source != "issue" {
		t.Fatal(issue)
	}
	reads := src.snapshots
	if replay, err := e.SelectScan(ctx, a, p); err != nil || !replay.Replayed || src.snapshots != reads {
		t.Fatal("read provider on retry", err)
	}
}

func TestSelectScanBusyAndConcurrentAdmission(t *testing.T) {
	for _, changed := range []bool{true, false} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			ctx, a := t.Context(), AdminEntry()
			e, rec := liveHarness(t)
			e.cfg.Scanners = []string{"ci", "issue"}
			f := &previewForge{recorder: rec}
			e.forge = f
			v := selectionPreview(t, e, "")
			p := pickDiscovery(v, 2)
			start, done, resume := make(chan struct{}), make(chan error, 1), make(chan struct{})
			f.wait = func(ctx context.Context) {
				close(start)
				select {
				case <-resume:
				case <-ctx.Done():
				}
			}
			go func() { _, err := e.SelectScan(ctx, a, p); done <- err }()
			select {
			case <-start:
			case err := <-done:
				t.Fatal("did not read", err)
			}
			if _, err := e.SelectScan(ctx, a, p); !errors.Is(err, ErrScanBusy) {
				t.Fatal("did not reject concurrent reader", err)
			}
			if changed {
				if err := e.Create(v.Repo, "intervening job", ""); err != nil {
					t.Fatal(err)
				}
			}
			close(resume)
			err := <-done
			if changed {
				if !errors.Is(err, errScanStale) || len(e.db.ScanReceipts) > 0 || len(e.db.Tasks) != 2 {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if res, err := e.SelectScan(ctx, a, p); err != nil || !res.Replayed || len(e.db.Tasks) != 2 {
					t.Fatal(res, err)
				}
			}
		})
	}
}
