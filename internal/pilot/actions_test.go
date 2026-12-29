package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func addManual(t *testing.T, e *Engine, title string) *Task {
	t.Helper()
	if err := e.Create("demo/checkout", title, ""); err != nil {
		t.Fatal(err)
	}
	return e.db.Tasks[0]
}

func TestBatchChecksAllBeforeCancel(t *testing.T) {
	e := offline(t)
	a, b := addManual(t, e, "a"), addManual(t, e, "b")
	ctx, task, ok := e.claim(t.Context())
	if !ok || task.ID != a.ID {
		t.Fatal("first task was not claimed")
	}
	state, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{nil, {a.ID, ""}, {a.ID, "missing"}, {a.ID, a.ID}} {
		if err := e.Batch(ids, "cancel"); err == nil {
			t.Fatal("invalid selection accepted", ids)
		}
	}
	b.Status = "publishing"
	ids := []string{a.ID, b.ID}
	if e.Batch(ids, "cancel") == nil || a.Status != "running" || ctx.Err() != nil {
		t.Fatal("invalid batch cancelled an active worker")
	}
	after, err := os.ReadFile(e.path)
	if err != nil || !bytes.Equal(state, after) {
		t.Fatal("failed preflight changed stored state", err)
	}
	b.Status = "queued"
	if err := e.Batch(ids, "cancel"); err != nil || !errors.Is(ctx.Err(), context.Canceled) || a.Status != "cancelled" || b.Status != "cancelled" {
		t.Fatal("cancellation did not cover the batch", err)
	}
	if e.Batch([]string{b.ID, a.ID}, "retry") == nil || b.Status != "cancelled" {
		t.Fatal("requeued before worker stopped")
	}
}

func TestBatchPersistenceFailureRollsBack(t *testing.T) {
	e := offline(t)
	a, b := addManual(t, e, "a"), addManual(t, e, "b")
	before, _ := json.Marshal(e.db.Tasks)
	e.path = filepath.Join(t.TempDir(), "missing", "state.json")
	if err := e.Batch([]string{b.ID, a.ID}, "prioritize"); err == nil {
		t.Fatal("accepted unpersisted batch")
	}
	after, _ := json.Marshal(e.db.Tasks)
	if e.fault == nil || !e.db.Paused || !bytes.Equal(before, after) || a.Prioritized || b.Prioritized {
		t.Fatal("partial state survived storage failure")
	}
}

func TestPrioritizeSurvivesRestart(t *testing.T) {
	e := offline(t)
	a, b := addManual(t, e, "a"), addManual(t, e, "b")
	c, d := addManual(t, e, "c"), addManual(t, e, "d")
	if err := e.Batch([]string{d.ID, c.ID}, "prioritize"); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	x.delay = 0
	if !x.find(d.ID).Prioritized || !x.find(c.ID).Prioritized {
		t.Fatal("priority marker not persisted")
	}
	for _, task := range []*Task{d, c, a, b} {
		got := x.find(task.ID)
		if got.Attempt != 0 || !x.step(t.Context()) || got.Attempt != 1 || got.Prioritized || !got.Created.Equal(task.Created) {
			t.Fatalf("unexpected claim order or timestamp: %+v", got)
		}
	}
}

func TestPrioritizePreservesBackoffAndDisabledRepo(t *testing.T) {
	e := offline(t)
	a, b := addManual(t, e, "a"), addManual(t, e, "b")
	b.Next = now().Add(time.Hour)
	if err := e.Action(b.ID, "prioritize"); err != nil || !e.step(t.Context()) || a.Attempt != 1 || b.Attempt != 0 {
		t.Fatal("priority bypassed delay", err)
	}
	e.cfg.Disabled = []string{b.Repo}
	if e.Action(b.ID, "prioritize") == nil || e.Action(b.ID, "cancel") != nil || e.Action(b.ID, "retry") == nil || b.Status != "cancelled" {
		t.Fatal("invalid disabled repository action")
	}
}

func TestArchiveRestoreAndDeduplication(t *testing.T) {
	e := offline(t)
	if n, err := e.Scan(t.Context(), ""); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	for e.step(t.Context()) {
	}
	var ids []string
	for _, task := range e.db.Tasks {
		ids = append(ids, task.ID)
	}
	if err := e.Batch(ids, "archive"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Scan(t.Context(), ""); n != 0 || err != nil {
		t.Fatal("archiving changed deduplication", n, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	for _, task := range x.db.Tasks {
		if !task.Archived || task.Status != "pr_open" || task.Diff == "" {
			t.Fatal("lost archived task", task)
		}
	}
	if err := x.Batch(ids, "restore"); err != nil {
		t.Fatal(err)
	}
	for _, task := range x.db.Tasks {
		if task.Archived || task.Status != "pr_open" || task.Attempt != 1 || task.Diff == "" {
			t.Fatal("restore changed execution", task)
		}
	}
	if x.step(t.Context()) || x.db.PRs != 3 || x.db.Today != 3 {
		t.Fatal("restore scheduled work")
	}
}

func TestRetryDeduplicatesIncludingOtherSelectedTasks(t *testing.T) {
	e := offline(t)
	first := addManual(t, e, "Same title")
	if err := e.Action(first.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	second := addManual(t, e, "SAME TITLE")
	if err := e.Action(first.ID, "retry"); !errors.Is(err, duplicate) {
		t.Fatal("duplicate manual retry", err)
	}
	if err := e.Action(second.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := e.Batch([]string{first.ID, second.ID}, "retry"); !errors.Is(err, duplicate) || first.Status != "cancelled" || second.Status != "cancelled" {
		t.Fatal("duplicate batch retry", err)
	}
	failed := addManual(t, e, "failed")
	failed.Attempt = 4
	failed.fail("backtrace")
	if err := e.Action(failed.ID, "archive"); err != nil {
		t.Fatal(err)
	}
	if err := e.Batch([]string{first.ID, failed.ID}, "retry"); err == nil || first.Status != "cancelled" {
		t.Fatal("retried archived task")
	}
	if err := e.Action(failed.ID, "restore"); err != nil {
		t.Fatal(err)
	}
	if err := e.Batch([]string{first.ID, failed.ID}, "retry"); err != nil {
		t.Fatal(err)
	}
	if first.Status != "queued" || failed.Status != "queued" || failed.Error != "" || failed.Feedback != "backtrace" || failed.Max != 5+e.cfg.Retries || failed.Attempt != 4 {
		t.Fatal("incorrect retry metadata")
	}
}

func TestActionsProtectPublishJournal(t *testing.T) {
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	task.Max = 1
	f.loseResponse = true
	if !e.step(t.Context()) || task.Status != "failed" || len(e.db.Pending) != 1 {
		t.Fatal(task)
	}
	if err := e.Action(task.ID, "archive"); err == nil {
		t.Fatal("archived pending publication")
	}
	if err := e.Action(task.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	if err := e.Action(task.ID, "cancel"); err == nil || task.Status != "queued" || len(e.db.Pending) != 1 {
		t.Fatal("dropped pending publication")
	}
	f.loseResponse = false
	if !e.step(t.Context()) || len(f.requested) != 1 || len(f.publications) != 2 || !reflect.DeepEqual(f.publications[0], f.publications[1]) || e.db.PRs != 1 {
		t.Fatal("retry rebuilt or lost verified patch")
	}
	if e.Action(task.ID, "archive") == nil {
		t.Fatal("archived open live PR")
	}
	f.status.State = "merged"
	f.status.RepoID, f.status.PRID = 17, 123
	f.status.HeadSHA, f.status.HeadRef, f.status.BaseRef = task.Head, task.Branch, task.Base
	e.poll(t.Context())
	if task.Status != "merged" || e.Action(task.ID, "archive") != nil || !task.Archived || task.PR == "" || task.Number != 9 {
		t.Fatal("archive lost PR metadata")
	}
}

func TestActionsCannotBypassApproval(t *testing.T) {
	e, f := liveHarness(t)
	e.cfg.Approval = true
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || task.ApprovalID == "" {
		t.Fatalf("missing approval candidate: %+v", task)
	}
	approval := task.ApprovalID
	for _, action := range []string{"cancel", "retry", "archive", "restore", "prioritize", "other"} {
		if e.Action(task.ID, action) == nil || task.Status != "awaiting_approval" || task.ApprovalID != approval || len(e.db.Pending) != 1 {
			t.Fatal(action)
		}
	}
	if e.step(t.Context()) || len(f.publications) != 0 {
		t.Fatal("published without approval")
	}
}
