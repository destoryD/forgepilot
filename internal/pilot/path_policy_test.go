package pilot

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func TestPathPolicyValidation(t *testing.T) {
	e, _ := liveHarness(t)
	c := e.cfg
	r := &c.Repos[0]
	oldScope := indexScope(*r)
	if oldScope != digest([]any{r.Name, r.Base, r.Paths}) {
		t.Fatal("legacy scope changed")
	}
	for _, bad := range [][]string{
		{""}, {"/root"}, {"/"}, {"."}, {".."}, {"./src"}, {"src//"}, {"src/../b"}, {"src/./b"}, {"a//b"},
		{"a/b "}, {"a/ b"}, {"a\tb"}, {"a\u202eb"}, {"C:/dir"}, {`dir\file`}, {"a/*.test"}, {"a/?.go"}, {"src/[ab]"},
		{"src/"}, {"src/x", "src/x"}, {strings.Repeat("a", 256)}, make([]string, 129),
	} {
		r.ExcludePaths = bad
		if c.Validate() == nil {
			t.Errorf("invalid path policy accepted %q", bad)
		}
	}
	r.Paths = []string{"src/", "src/released.txt", "src/private/included"}
	r.ExcludePaths = []string{"src/private/", "src/released.txt", "test-fixtures/", "go.mod", ".env", "私有目录/"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if oldScope == indexScope(*r) {
		t.Fatal("stale index scope")
	}
	for name, want := range map[string]bool{
		"src/ok": true, "src/private/p": false, "src/private/included": false, "src/private2/p": true,
		"src/released.txt": false, "src/released.txt.bak": true, "src/Private/p": true, "src2/p": false,
		"src/../other": false, "src/.env": false,
	} {
		if got := allowed(*r, name); got != want {
			t.Errorf("%q: got %v", name, got)
		}
	}
	if _, err := checkPatch(c, *r, nil, map[string]string{"src/private/ignored": "x"}); err == nil || strings.Contains(err.Error(), "ignored") {
		t.Fatal("unsafe patch or echoed private name")
	}
	r.ExcludePaths = []string{"src/private/", "src/released.txt"}
	r.Paths = []string{"src/private/included", "src/released.txt"}
	if c.Validate() == nil {
		t.Fatal("all paths shadowed")
	}
	if _, err := overlay(e.cfg, fields{"exclude_paths": json.RawMessage("[]")}); err == nil {
		t.Fatal("online path change allowed")
	}
}

type pathScopeFixture struct {
	*recorder
	files   map[string]string
	edits   map[string]string
	reviews []agent.Task
}

func (f *pathScopeFixture) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	return forge.Snapshot{SHA: strings.Repeat("a", 40), Files: f.files}, nil
}
func (f *pathScopeFixture) Propose(ctx context.Context, req agent.Task) (agent.Proposal, error) {
	p, err := f.recorder.Propose(ctx, req)
	if f.edits != nil {
		p.Changes = f.edits
	}
	return p, err
}
func (f *pathScopeFixture) Review(ctx context.Context, req agent.Task, p agent.Proposal) (agent.Review, error) {
	f.reviews = append(f.reviews, req)
	return f.recorder.Review(ctx, req, p)
}

func TestPathPolicySnapshotSandboxAndModels(t *testing.T) {
	e, rec := liveHarness(t)
	r := &e.cfg.Repos[0]
	r.Paths = []string{"src/", "src/omitted.go"}
	r.ExcludePaths = []string{"src/private/", "src/omitted.go", "docs/internal/"}
	f := &pathScopeFixture{recorder: rec, files: map[string]string{
		"src/y": "old", "src/private/hidden.go": "private", "src/omitted.go": "omitted", "docs/internal/report": "private",
		"go.mod": "module sample", "tools/run.sh": "test entrypoint",
	}}
	e.forge, e.models = f, f
	e.test = func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if !maps.Equal(files, map[string]string{"src/y": "new", "go.mod": "module sample", "tools/run.sh": "test entrypoint"}) {
			t.Fatal("wrong sandbox inputs", files)
		}
		return "", nil
	}
	if !e.step(t.Context()) || len(f.requested) != 1 || len(f.reviews) != 1 || len(f.publications) != 1 {
		t.Fatal("authorized work failed")
	}
	for _, req := range []agent.Task{f.requested[0], f.reviews[0]} {
		if !maps.Equal(req.Files, map[string]string{"src/y": "old"}) || !slices.Equal(req.Allowed, []string{"src/"}) {
			t.Fatalf("overbroad role input: %+v", req)
		}
	}
	if len(f.files) != 6 {
		t.Fatal("mutated shared snapshot")
	}
	f.edits = map[string]string{"src/private/new.go": "forbidden"}
	if err := e.Create(r.Name, "second job", ""); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) || len(f.reviews) != 1 || len(f.publications) != 1 || e.db.Tasks[0].Diff != "" {
		t.Fatal("reviewed or published excluded patch")
	}
	if strings.Contains(e.db.Tasks[0].Feedback, "private") {
		t.Fatal("leaked rejected filename")
	}
}

func TestPathPolicyScanAndKnowledge(t *testing.T) {
	e, f := knowledgeEngine(t)
	r := &e.cfg.Repos[0]
	f.snap.Files = map[string]string{
		"src/live.go":         "package src\n// TODO(forgepilot): visible\nfunc Visible(){}\n",
		"src/hidden.go":       "package src\n// TODO(forgepilot): hidden\nfunc Hidden(){}\n",
		"src/draft/data.go":   "package draft\n// TODO(forgepilot): draft\nfunc Draft(){}\n",
		"src/private_test.go": "package src\nfunc TestThing(){Visible()}\n",
	}
	if err := e.Reindex(t.Context(), r.Name); err != nil {
		t.Fatal(err)
	}
	r.ExcludePaths = []string{"src/hidden.go", "src/draft/", "src/private_test.go"}
	k, err := e.SearchKnowledge(r.Name, "", "files", 1)
	if err != nil || k.Indexed || k.FileCount != 0 {
		t.Fatal("stale index served", err)
	}
	if err = e.Reindex(t.Context(), r.Name); err != nil {
		t.Fatal(err)
	}
	k, err = e.SearchKnowledge(r.Name, "", "files", 1)
	if err != nil || !k.Indexed || k.FileCount != 1 || k.Files[0].Path != "src/live.go" {
		t.Fatal("bad index", k, err)
	}
	if n, err := e.ScanRepository(t.Context(), "todo", r.Name); err != nil || n != 1 || e.db.Tasks[0].Title != "visible" {
		t.Fatal(n, err)
	}
	if n, err := e.ScanRepository(t.Context(), "missing_test", r.Name); err != nil || n != 1 {
		t.Fatal("excluded test used as evidence", n, err)
	}
	r.ExcludePaths = append(r.ExcludePaths, "src/live_test.go")
	if got := discover(t.Context(), *r, f.snap.Files, []string{"missing_test"}); len(got) != 0 {
		t.Fatal("targeted excluded test", got)
	}
	r.ExcludePaths = append(r.ExcludePaths, "src/live.go")
	k, err = e.SearchKnowledge(r.Name, "", "tasks", 1)
	if err != nil || k.HistoryMatches != 0 {
		t.Fatal("stale discovery history", k, err)
	}
}

func TestPathPolicyDeploymentNarrowing(t *testing.T) {
	for _, state := range []string{"awaiting_approval", "replay", "queued", "pr_open"} {
		t.Run(state, func(t *testing.T) {
			e, f := liveHarness(t)
			task := e.db.Tasks[0]
			e.cfg.Approval = state == "awaiting_approval" || state == "replay"
			if state == "queued" {
				f.reject = true
			}
			if !e.step(t.Context()) {
				t.Fatal("not started")
			}
			if state == "replay" {
				if err := e.Decide(task.ID, task.ApprovalID, "approve", ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			cfg := e.defaults
			cfg.Repos[0].ExcludePaths = []string{"src/y"}
			x, err := Open(cfg, f, f, e.test)
			if err != nil {
				t.Fatal(err)
			}
			defer x.Close()
			task = x.find(task.ID)
			b, err := x.View()
			if err != nil || strings.Contains(string(b), "src/y") || strings.Contains(string(b), "path_info") || !strings.Contains(task.Diff, "src/y") {
				t.Fatal("sensitive task leaked or original overwritten", err)
			}
			if h, _ := x.AttemptHistory(task.ID); len(h) > 0 {
				t.Fatal("stale execution history exposed")
			}
			writes := len(f.publications)
			switch state {
			case "awaiting_approval":
				if x.Decide(task.ID, task.ApprovalID, "approve", "") == nil {
					t.Fatal("approval passed")
				}
			case "pr_open":
				f.status = taskSignal(task, "changes_requested", "fix this")
				f.status.BaseSHA = strings.Repeat("a", 40)
				if err := x.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "failed" {
					t.Fatal("repair queued", task.Status, err)
				}
			default:
				task.Next = time.Time{}
				if !x.step(t.Context()) || task.Status != "failed" {
					t.Fatal("stale task not stopped", task.Status)
				}
			}
			if len(f.publications) != writes || len(f.requested) != 1 {
				t.Fatal("replayed stale work")
			}
		})
	}
}

func TestPathPolicySourceAndLastPublishedSurviveReplacement(t *testing.T) {
	e, rec := liveHarness(t)
	f := &pathScopeFixture{recorder: rec, files: map[string]string{
		"src/y": "old", "src/z": "old", "src/old.go": "package old\n// TODO(forgepilot): update\n",
	}}
	e.forge, e.models = f, f
	e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
	if e.Action(e.db.Tasks[0].ID, "cancel") != nil {
		t.Fatal("cancel fixture")
	}
	if n, err := e.Scan(t.Context(), "todo"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "pr_open" {
		t.Fatal(job.Status)
	}
	f.status = taskSignal(job, "changes_requested", "rework")
	f.status.BaseSHA = strings.Repeat("a", 40)
	if err := e.SyncPRs(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	job.Next = time.Time{}
	f.edits = map[string]string{"src/z": "new"}
	f.reject = true
	if !e.step(t.Context()) || job.Status != "queued" || !slices.Equal(job.Files, []string{"src/z"}) {
		t.Fatal("replacement not prepared")
	}
	for _, p := range []string{"src/old.go", "src/y", "src/z"} {
		r := e.cfg.Repos[0]
		r.ExcludePaths = []string{p}
		if taskPathsAllowed(r, job) {
			t.Fatal("lost path history", p)
		}
	}
	job.Next = time.Time{}
	job.Feedback = "obsolete-context"
	e.cfg.Repos[0].ExcludePaths = []string{"other-folder/"}
	if !e.step(t.Context()) || len(f.requested) != 3 || strings.Contains(f.requested[2].Feedback, "obsolete-context") || strings.Contains(f.requested[2].Feedback, "src/z") {
		t.Fatal("old feedback or diff leaked")
	}
}

func TestPathPolicyDoesNotEchoExcludedMetadata(t *testing.T) {
	e, f := liveHarness(t)
	e.cfg.Repos[0].ExcludePaths = []string{"src/hidden/", "x"}
	task := e.db.Tasks[0]
	task.Description = "Fix src/hidden/private.go"
	if !e.step(t.Context()) || task.Status != "failed" || len(f.requested) != 0 {
		t.Fatal("explicit excluded path sent to provider")
	}
	other := addManual(t, e, "example")
	other.Feedback = "last check failed in src/hidden/private.go"
	other.PathInfo.Scope = indexScope(e.cfg.Repos[0])
	if !e.step(t.Context()) || len(f.requested) != 1 || strings.Contains(f.requested[0].Feedback, "hidden") {
		t.Fatal("excluded review or test metadata sent to provider")
	}
}
