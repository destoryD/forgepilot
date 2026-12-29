package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func manualBatch(titles ...string) BulkTaskRequest {
	r := BulkTaskRequest{IdempotencyKey: "unique-batch-0001"}
	for _, title := range titles {
		r.Items = append(r.Items, BulkTaskItem{Repo: "demo/checkout", Title: title})
	}
	return r
}

func TestBulkTasksPreviewCommitOrderAndRestart(t *testing.T) {
	e := offline(t)
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/shop", Base: "develop", Paths: []string{"shop/"}})
	old := addManual(t, e, "old")
	p := manualBatch(" old ", "New", "NEW", "First", "New", "Second")
	p.Items[0].Priority = true
	p.Items[1].Description = strings.Repeat("测", 4000)
	p.Items[1].Labels = []string{" API ", "后端"}
	p.Items[2].Labels = []string{"different"}
	p.Items[3].Priority, p.Items[5].Priority = true, true
	p.Items[4].Repo = "demo/shop"

	before := digest(e.db)
	tag, _ := e.Changes()
	v, err := e.BulkTasks(AdminEntry(), p, true)
	if err != nil || v.Ready || v.Creatable != 4 || v.Skipped != 2 || v.Created != 0 || v.Remaining != e.cfg.Daily-1 ||
		v.Items[0].Status != "existing" || v.Items[0].TaskID != old.ID || v.Items[2].Status != "repeated" || v.Items[2].DuplicateOf != 2 {
		t.Fatal(v, err)
	}
	if _, err = e.BulkTasks(AdminEntry(), p, false); err == nil {
		t.Fatal("implicit skip")
	}
	p.SkipDuplicates = true
	v, err = e.BulkTasks(AdminEntry(), p, true)
	if err != nil || !v.Ready || len(v.PreviewID) != 64 || digest(e.db) != before {
		t.Fatal("preview had side effects", v, err)
	}
	if got, _ := e.Changes(); got != tag {
		t.Fatal("preview invalidated readers")
	}
	p.PreviewID = v.PreviewID
	r, err := e.BulkTasks(AdminEntry(), p, false)
	if err != nil || !r.Ready || r.Replayed || r.Created != 4 || r.Skipped != 2 || r.Items[2].TaskID != r.Items[1].TaskID ||
		r.Items[1].Status != "created" || old.Prioritized || e.db.Today != 5 || len(e.db.Tasks) != 5 {
		t.Fatal("incorrect commit", r, err)
	}
	for i, j := range []int{3, 5, 0, 1, 4} {
		task := e.db.Tasks[len(e.db.Tasks)-1-i]
		if task.ID != r.Items[j].TaskID || task.Prioritized != (i < 2) || task.Source != "manual" || task.Branch != e.cfg.Workflow.branch(task.ID) {
			t.Fatal("wrong queue order", i)
		}
	}
	first := e.find(r.Items[1].TaskID)
	if !slices.Equal(first.Labels, []string{"API", "后端"}) || first.Description != p.Items[1].Description || e.find(r.Items[4].TaskID).Base != "develop" {
		t.Fatal("changed metadata or base")
	}
	if err = e.Create("demo/shop", " NEW ", ""); err != duplicate {
		t.Fatal("single create missed bulk duplicate", err)
	}
	_, audit := e.AccessList()
	if len(audit) != 1 || audit[0].Action != "tasks.bulk" || audit[0].Target != r.BatchID || audit[0].Actor != "root" {
		t.Fatal("missing atomic audit")
	}
	if err = e.Action(first.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(e.path)
	if err != nil || bytes.Contains(raw, []byte(p.IdempotencyKey)) || CheckState("demo", bytes.NewReader(raw)) != nil {
		t.Fatal("key disclosed or invalid persisted state")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	// The preview is stale, a created task was cancelled and the submitted
	// whitespace changed. A replay still returns exactly the original IDs.
	p.Items[0].Title = "old"
	p.Items[1].Labels[0] = "API"
	replay, err := x.BulkTasks(AdminEntry(), p, false)
	if err != nil || !replay.Replayed || replay.BatchID != r.BatchID || !slices.Equal(replay.Items, r.Items) || x.db.Today != 5 {
		t.Fatal("lost replay", replay, err)
	}
	replay.Items[1].TaskID = "mutated"
	if x.db.BulkReceipts[0].Result.Items[1].TaskID != first.ID {
		t.Fatal("shared receipt slice")
	}
	p.Items[2].Priority = true
	if _, err = x.BulkTasks(AdminEntry(), p, false); err == nil {
		t.Fatal("same key accepted different content")
	}
	view, err := x.View()
	if err != nil || bytes.Contains(view, []byte("bulk_receipts")) || bytes.Contains(view, []byte(r.BatchID)) || bytes.Contains(view, []byte(x.db.BulkReceipts[0].Key)) {
		t.Fatal("receipt leaked through task view")
	}
}

func TestBulkTasksRejectsInvalidRowsAndQuota(t *testing.T) {
	e := offline(t)
	e.cfg.Repos[0].ExcludePaths = []string{"checkout/private/"}
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/disabled", Base: "main"})
	e.cfg.Disabled = []string{"demo/disabled"}
	addManual(t, e, "old")
	p := manualBatch("ok", "OLD", "bad\nline", strings.Repeat("x", 161), "path", "no", "disabled", "big")
	p.SkipDuplicates = true
	p.Items[1].Labels = []string{"A", "a"}
	p.Items[4].Description = "fix checkout/private/main.go"
	p.Items[5].Repo, p.Items[6].Repo = "demo/missing", "demo/disabled"
	p.Items[7].Description = strings.Repeat("长", 4001)
	before := digest(e.db)
	v, err := e.BulkTasks(AdminEntry(), p, true)
	if err != nil || v.Ready || v.Creatable != 1 || v.Error == "" {
		t.Fatal(v, err)
	}
	for _, row := range v.Items[1:] {
		if row.Status != "invalid" || row.Error == "" || row.TaskID != "" {
			t.Fatal("silently skipped invalid row", row)
		}
	}
	if _, err = e.BulkTasks(AdminEntry(), p, false); err == nil || digest(e.db) != before {
		t.Fatal("partial write on invalid row")
	}
	p = manualBatch("old", "OLD")
	p.SkipDuplicates = true
	if _, err = e.BulkTasks(AdminEntry(), p, false); err == nil || digest(e.db) != before {
		t.Fatal("empty commit accepted")
	}
	e.cfg.Daily = 2
	p = manualBatch("one", "two")
	if _, err = e.BulkTasks(AdminEntry(), p, false); err == nil || digest(e.db) != before {
		t.Fatal("quota not atomic")
	}
	e.db.Day = "2000-01-01"
	before = digest(e.db)
	v, err = e.BulkTasks(AdminEntry(), p, true)
	if err != nil || !v.Ready || v.Remaining != 2 || digest(e.db) != before {
		t.Fatal("read-only UTC rollover", v, err)
	}
	p.PreviewID = v.PreviewID
	if _, err = e.BulkTasks(AdminEntry(), p, false); err != nil || e.db.Today != 2 || len(e.db.Tasks) != 3 {
		t.Fatal("UTC admission", err)
	}
}

func TestBulkTasksRejectsPreviewDrift(t *testing.T) {
	e, f := liveHarness(t)
	p := manualBatch("new")
	v, err := e.BulkTasks(AdminEntry(), p, true)
	if err != nil || !v.Ready || v.Items[0].AttemptUSD <= 0 {
		t.Fatal(v, err)
	}
	p.PreviewID = v.PreviewID
	reject := func() {
		t.Helper()
		before := digest(e.db)
		if _, err := e.BulkTasks(AdminEntry(), p, false); err == nil || !strings.Contains(err.Error(), "重新预览") || digest(e.db) != before {
			t.Fatal("stale preview accepted", err)
		}
	}
	p.Items[0].Priority = true
	reject()
	p.Items[0].Priority = false
	original := p.IdempotencyKey
	p.IdempotencyKey = "changed-request-key"
	reject()
	p.IdempotencyKey = original
	applyPolicy(t, e, `{"model_routes":[{"source":"manual","main":{"model":"route","input_per_million_usd":2}}]}`)
	reject()
	next, err := e.BulkTasks(AdminEntry(), p, true)
	if err != nil || next.Items[0].Route != 1 || next.Items[0].AttemptUSD <= v.Items[0].AttemptUSD {
		t.Fatal("wrong route", next, err)
	}
	p.PreviewID = next.PreviewID
	addManual(t, e, "other")
	reject()
	next, err = e.BulkTasks(AdminEntry(), p, true)
	if err != nil {
		t.Fatal(err)
	}
	p.PreviewID = next.PreviewID
	r, err := e.BulkTasks(AdminEntry(), p, false)
	if err != nil || routeSnapshot(t, e, r.Items[0].TaskID).AttemptUSD != next.Items[0].AttemptUSD {
		t.Fatal("preview diverged from scheduler", err)
	}
	if replay, err := e.BulkTasks(AdminEntry(), p, false); err != nil || !replay.Replayed {
		t.Fatal("stale preview blocked replay", err)
	}
	if len(f.requested) != 0 || len(f.publications) != 0 || e.db.Spent != 0 || e.reserved != 0 || e.db.PRs != 0 {
		t.Fatal("admission triggered external work or spending")
	}
}

func TestBulkTasksConcurrentAndWriteFailure(t *testing.T) {
	e := offline(t)
	p := manualBatch("a", "b", "c")
	var wg sync.WaitGroup
	results := make([]BulkTaskResult, 12)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := e.BulkTasks(AdminEntry(), p, false)
			if err != nil {
				t.Error(err)
			}
			results[i] = v
		}()
	}
	wg.Wait()
	first := 0
	for _, v := range results {
		if v.BatchID != results[0].BatchID || v.Created != 3 {
			t.Fatal("concurrent IDs diverged")
		}
		if !v.Replayed {
			first++
		}
	}
	if first != 1 || len(e.db.Tasks) != 3 || e.db.Today != 3 || len(e.db.Access.Audit) != 1 || len(e.db.BulkReceipts) != 1 {
		t.Fatal("multiple commits")
	}
	e.path = filepath.Join(t.TempDir(), "missing", "state.json")
	p = manualBatch("x", "y")
	p.IdempotencyKey = "another-key-0001"
	if _, err := e.BulkTasks(AdminEntry(), p, false); !errors.Is(err, ErrBulkUnavailable) || !e.db.Paused ||
		e.fault == nil || len(e.db.Tasks) != 3 || e.db.Today != 3 || len(e.db.Access.Audit) != 1 || len(e.db.BulkReceipts) != 1 {
		t.Fatal("failed save leaked tasks, receipts or audit", err)
	}
}

func TestBulkTasksRestoreAndActorScope(t *testing.T) {
	e := offline(t)
	raw, actor, err := e.MintForRepos("operator", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	p := manualBatch("private-task-name")
	p.Items[0].Description = "private instructions"
	p.Items[0].Labels = []string{"private-label"}
	v, err := e.BulkTasks(actor, p, true)
	if err != nil {
		t.Fatal(err)
	}
	p.PreviewID = v.PreviewID
	if _, err = e.BulkTasks(AdminEntry(), p, false); err == nil {
		t.Fatal("preview crossed identities")
	}
	if _, err = e.BulkTasks(actor, p, false); err != nil {
		t.Fatal(err)
	}
	root := manualBatch("administrative batch")
	committed, err := e.BulkTasks(AdminEntry(), root, false)
	if err != nil {
		t.Fatal(err)
	}
	draft := manualBatch("unsubmitted")
	draft.IdempotencyKey = "draft-key-00000001"
	v, err = e.BulkTasks(AdminEntry(), draft, true)
	if err != nil {
		t.Fatal(err)
	}
	draft.PreviewID = v.PreviewID
	private, err := json.Marshal(e.db.BulkReceipts)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{raw, actor.ID, p.IdempotencyKey, p.PreviewID, p.Items[0].Title, p.Items[0].Description, p.Items[0].Labels[0]} {
		if bytes.Contains(private, []byte(forbidden)) {
			t.Fatal("sensitive plaintext in receipt")
		}
	}
	// Mirror the deployment restore policy: clear all delegated credentials,
	// retain audit and queue data, and pause before scheduler startup.
	restored := e.db
	restored.Access = e.accessCopy()
	restored.Access.Tokens = nil
	restored.Paused = true
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if err = replace(e.path, restored); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if _, ok := x.AuthenticateToken(raw); ok {
		t.Fatal("old token survived restore")
	}
	if _, err = x.BulkTasks(actor, p, false); err != ErrBulkForbidden {
		t.Fatal("stale delegated receipt returned")
	}
	_, other, err := x.MintForRepos(actor.Name, actor.Role, 1, actor.Repositories)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.BulkTasks(other, p, false); err == nil {
		t.Fatal("new identity replayed former operator's receipt")
	}
	if _, err = x.BulkTasks(AdminEntry(), draft, false); err == nil {
		t.Fatal("old uncommitted preview survived server restart")
	}
	replay, err := x.BulkTasks(AdminEntry(), root, false)
	if err != nil || !replay.Replayed || committed.BatchID != replay.BatchID || x.db.Today != 2 {
		t.Fatal("lost committed administrator receipt")
	}
}

func TestBulkTasksReceiptIntegrityAndBounds(t *testing.T) {
	e := offline(t)
	e.cfg.Daily = 200
	for _, n := range []int{0, 1, maxBulkTasks + 1} {
		p := BulkTaskRequest{Items: make([]BulkTaskItem, n), IdempotencyKey: "valid-key-000001"}
		if n == 1 {
			p.IdempotencyKey = ""
		}
		if _, err := e.BulkTasks(AdminEntry(), p, false); !errors.Is(err, ErrBulkFormat) {
			t.Fatal(n, err)
		}
	}
	p := manualBatch()
	for i := range maxBulkTasks {
		p.Items = append(p.Items, BulkTaskItem{Repo: "demo/checkout", Title: fmt.Sprintf("item %d", i)})
	}
	r, err := e.BulkTasks(AdminEntry(), p, false)
	if err != nil || r.Created != maxBulkTasks || e.db.validateBulkReceipts() != nil {
		t.Fatal(err)
	}
	r.Items[0].TaskID = "changed"
	receipt := e.db.BulkReceipts[0]
	if receipt.Result.Items[0].TaskID == "changed" {
		t.Fatal("aliasing commit result")
	}
	for _, change := range []func(*bulkReceipt){
		func(b *bulkReceipt) { b.Key = "bad" },
		func(b *bulkReceipt) { b.Result.Items[0].Status = "repeated" },
		func(b *bulkReceipt) { b.Result.Items[0].TaskID = b.Result.Items[1].TaskID },
		func(b *bulkReceipt) { b.Result.Items[0].AttemptUSD = -1 },
		func(b *bulkReceipt) { b.Result.Created-- },
	} {
		b := receipt
		b.Result.Items = slices.Clone(receipt.Result.Items)
		change(&b)
		e.db.BulkReceipts = []bulkReceipt{b}
		if e.db.validateBulkReceipts() == nil {
			t.Fatal("accepted corrupt receipt")
		}
	}
	e.db.BulkReceipts = make([]bulkReceipt, maxBulkReceipts+1)
	if e.db.validateBulkReceipts() == nil {
		t.Fatal("accepted oversized ledger")
	}
	// Keep the original slice intact in case a write fails after eviction.
	prior := []bulkReceipt{receipt}
	for i := range maxBulkReceipts - 1 {
		prior = keepBulkReceipt(bulkReceipt{Key: fmt.Sprint(i)}, prior)
	}
	next := keepBulkReceipt(bulkReceipt{Key: "new"}, prior)
	if len(next) != maxBulkReceipts || next[0].Key != "new" || next[maxBulkReceipts-1].Key != "0" || prior[maxBulkReceipts-1].Key != receipt.Key {
		t.Fatal("receipt eviction")
	}
}
