package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Test fixtures that do not supply deployment credentials.
func buildIndex(ctx context.Context, repo Repo, snapshot forge.Snapshot) (RepoIndex, error) {
	return (&Engine{}).buildIndex(ctx, repo, snapshot)
}

func TestKnowledgeFilterBeforeIndexLimits(t *testing.T) {
	e, source := knowledgeEngine(t)
	repo := e.cfg.Repos[0].Name
	const main, other, spare, token = "FixtureMainKey", "FixtureOtherKey", "FixtureSpareKey", "ghp_1234567890abcdef"
	e.models.(*agent.Client).APIKey = main
	e.SetProviderKeys(map[string]string{"extra": other})
	pool, err := agent.NewKeyPool(other, []string{spare})
	if err != nil {
		t.Fatal(err)
	}
	e.SetProviderPools(map[string]*agent.KeyPool{"extra": pool})
	files := map[string]string{"src/task-decomposition.go": "package x\nfunc Visible() {}"}
	var src strings.Builder
	for i := 0; i < symbolLimit; i++ {
		fmt.Fprintf(&src, "export const %s%d = 0\n", main, i)
	}
	for _, key := range []string{main, other, spare, token} {
		files["src/"+key+".go"] = "package x\nfunc Hidden() {}"
		fmt.Fprintf(&src, "export const %s = 0\n", key)
	}
	files["src/visible.ts"] = src.String() + "export const Allowed = 'private body'\n"
	source.snap.Files = files
	if err := e.Reindex(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	got, err := e.SearchKnowledge(repo, "", "files", 1)
	if err != nil || got.Truncated || got.FileCount != 2 || got.SymbolCount != 2 || got.Languages["Go"] != 1 || got.Languages["TypeScript"] != 1 {
		t.Fatal("private fields affected index limits or counts", err)
	}
	raw, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	requirePrivate(t, json.RawMessage(raw), main, other, spare, token, "Hidden", "private body")
	for _, q := range []string{main, other, spare, token, "Hidden"} {
		k, err := e.SearchKnowledge(repo, q, "all", 1)
		if err != nil || k.FileMatches != 0 || k.HistoryMatches != 0 {
			t.Fatal("matched filtered field", err)
		}
	}
	if source.calls != 1 {
		t.Fatal("reads must not fetch a snapshot")
	}
}

func TestKnowledgeScrubOnRestart(t *testing.T) {
	e, source := knowledgeEngine(t)
	const key = "PreviouslyOrdinary"
	repo := e.cfg.Repos[0].Name
	source.snap.Files = map[string]string{
		"src/" + key + ".js": "export function Removed() {}",
		"src/b.go":           "package x\nfunc Before() {}\nfunc " + key + "() {}\nfunc After() {}",
		"src/c.md":           "private body",
	}
	if err := e.Reindex(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	old := e.db.Knowledge[repo]
	if old.Truncated || len(old.Files) != 3 || len(old.Files[1].Symbols) != 3 {
		t.Fatal("invalid fixture")
	}
	original := digest(old)
	keys := map[string]string{"extra": key}
	e.SetProviderKeys(keys)
	check := func(e *Engine) {
		t.Helper()
		got, err := e.SearchKnowledge(repo, "", "files", 1)
		if err != nil || !got.Indexed || !got.Truncated || got.FileCount != 2 || got.FileMatches != 2 || got.SymbolCount != 2 ||
			got.Languages["JavaScript"] != 0 || got.SHA != old.SHA || got.IndexedAt == nil || !got.IndexedAt.Equal(old.IndexedAt) ||
			len(got.Files) != 2 || len(got.Files[0].Symbols) != 2 || got.Files[0].Symbols[1] != (Symbol{"After", 4}) {
			t.Fatal("incorrect cleaned snapshot", err)
		}
		requirePrivate(t, got, key, "Removed")
	}
	check(e)
	if digest(e.db.Knowledge[repo]) != original {
		t.Fatal("read changed shared index")
	}
	e.Close()
	next, err := OpenWithProviderKeys(e.cfg, source, &agent.Client{}, agent.Test, keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	check(next)
	raw, err := os.ReadFile(next.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	requirePrivate(t, json.RawMessage(raw), key, "Removed")
	idx := next.db.Knowledge[repo]
	if !idx.Truncated || idx.Scope != old.Scope || len(idx.Files) != 2 || source.calls != 1 {
		t.Fatal("startup did not persist cleanup locally")
	}
	if err := next.Reindex(t.Context(), repo); err != nil || next.db.Knowledge[repo].Truncated || source.calls != 2 {
		t.Fatal("explicit clean reindex failed", err)
	}
}

func TestKnowledgeScrubInvalidatesOldQuote(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	const key = "PreviousFixtureName"
	// Do not remove either selected path. The stale quote must still fail
	// even when the caller could obtain a new quote for the same inputs.
	planIndexFixture(t, e, "src/a.go", "src/b.go", "src/"+key+".go")
	req := indexedPlanningRequest(t, e)
	if e.save() != nil || e.Close() != nil {
		t.Fatal("could not save original snapshot")
	}
	next, err := OpenWithProviderKeys(e.cfg, f, f, e.test, map[string]string{"extra": key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	fresh, err := next.PreviewPlan(req.PlanInput)
	if err != nil || fresh.PlanIndexPreview == nil || !fresh.Truncated || fresh.Revision == req.Revision {
		t.Fatal("stale quote remained current after cleanup", err)
	}
	if _, err := next.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 0 || next.db.Spent != 0 || len(next.db.Plans) != 0 {
		t.Fatal("stale quote triggered model activity")
	}
}

func TestKnowledgePrivateTaskCounts(t *testing.T) {
	e, _ := knowledgeEngine(t)
	repo := e.cfg.Repos[0].Name
	const key = "FixtureOpaqueKey"
	for i := 0; i < 14; i++ {
		if err := e.Create(repo, fmt.Sprintf("History %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	last := e.db.Tasks[13]
	last.Files = []string{"src/ordinary.go", "src/" + key + ".go"}
	last.Number = 72
	last.fail("test failure")
	e.db.Tasks[12].Title = "Title " + key
	e.models.(*agent.Client).APIKey = key
	original := digest(e.db)
	for _, q := range []string{"", "History"} {
		k, err := e.SearchKnowledge(repo, q, "all", 1)
		if err != nil || k.HistoryMatches != 12 || k.Pages != 1 || len(k.History) != 12 {
			t.Fatal("private task counted", err)
		}
		if _, err := e.SearchKnowledge(repo, q, "tasks", 2); err == nil {
			t.Fatal("unexpected second page")
		}
	}
	for kind, q := range map[string]string{"all": key, "tasks": "ordinary", "prs": "#72", "failures": ""} {
		k, err := e.SearchKnowledge(repo, q, kind, 1)
		if err != nil || k.HistoryMatches != 0 || len(k.History) != 0 {
			t.Fatal("private task matched", kind, err)
		}
	}
	if digest(e.db) != original {
		t.Fatal("task history changed")
	}
}

func TestPrivacyTaskCallCredentialsAcrossProjections(t *testing.T) {
	e, _ := knowledgeEngine(t)
	const key, provider, role = "OldSampleLabel", "SampleProvider", "SampleReviewer"
	if err := e.Create(e.cfg.Repos[0].Name, "Review old billing data", ""); err != nil {
		t.Fatal(err)
	}
	job := e.db.Tasks[0]
	model := "previous-" + key
	job.Logs = []Event{{now(), role + " · " + provider + " / " + model}, {now(), "ordinary entry"}}
	job.Calls = []CallRecord{
		{Time: now(), Attempt: 1, Stage: "code", Name: role, Model: model, Provider: provider, Status: "ok", Cost: .42, Usage: agent.Usage{Input: 100}},
		{Time: now(), Attempt: 1, Stage: "review", Name: "Review", Model: "ordinary-model", Provider: "default", Status: "ok"},
	}
	e.models.(*agent.Client).APIKey = key
	e.SetProviderKeys(map[string]string{"extra": provider, "another": role})
	viewer := reportDelegate(t, e, "viewer")
	original := digest(e.db)
	for _, actor := range []AccessEntry{AdminEntry(), viewer} {
		for _, view := range []string{"full", "report", "detail"} {
			var response TaskView
			var err error
			if view == "detail" {
				response, err = e.TaskDetail(actor, job.ID, "")
			} else {
				response, err = e.StateView(actor, view, "")
			}
			if err != nil || !bytes.Contains(response.Body, []byte("ordinary-model")) {
				t.Fatal("lost safe call", view, err)
			}
			requirePrivate(t, json.RawMessage(response.Body), key, provider, role)
			if view == "detail" {
				var item Task
				if err := json.Unmarshal(response.Body, &item); err != nil || len(item.Calls) != 2 || len(item.Logs) != 2 ||
					item.Logs[0].Message != privateText || item.Logs[1].Message != "ordinary entry" ||
					item.Calls[0].Model != privateText || item.Calls[0].Cost != .42 || item.Calls[0].Usage.Input != 100 {
					t.Fatal("redaction changed accounting or ordinary messages", err)
				}
			}
		}
		logs := readLogs(t, e, actor, LogQuery{})
		requirePrivate(t, logs, key, provider, role)
		if logs.Total != 4 || readLogs(t, e, actor, LogQuery{Q: "ordinary"}).Total != 2 {
			t.Fatal("redaction hid whole events")
		}
		for _, query := range []LogQuery{{Q: key}, {Q: provider}, {Q: role}, {Agent: role}} {
			if matches := readLogs(t, e, actor, query); matches.Total != 0 || len(matches.Events) != 0 {
				t.Fatal("private model label visible in log search")
			}
		}
	}
	if digest(e.db) != original {
		t.Fatal("mutated historical task")
	}
}

func TestPrivacyPlanningCredentialProjection(t *testing.T) {
	e, _ := knowledgeEngine(t)
	const key, provider = "FixtureOpaqueKey", "FixtureExtraKey"
	e.models.(*agent.Client).APIKey = key
	e.SetProviderKeys(map[string]string{"extra": provider})
	safe := PlanRecord{Repo: e.cfg.Repos[0].Name, Estimate: .5, Call: CallRecord{
		Name: "规划", Stage: "goal", Provider: "default", Model: "ordinary", Status: "ok", Cost: .42, Attempt: 1, Time: now(),
	}}
	collision := safe
	collision.Call.Model, collision.Call.Provider = "model-"+key, provider
	e.db.Plans = []planReceipt{{PlanRecord: collision}, {PlanRecord: safe}}
	original := digest(e.db)
	collision.Call.Model, collision.Call.Provider = privateText, privateText
	history := e.PlanHistory()
	if len(history) != 2 || history[0] != collision || history[1] != safe {
		t.Fatal("invalid history projection")
	}
	admin, err := e.StateView(AdminEntry(), "report", "")
	if err != nil {
		t.Fatal(err)
	}
	requirePrivate(t, json.RawMessage(admin.Body), key, provider)
	var report struct {
		Planning []PlanRecord `json:"planning_calls"`
	}
	if err := json.Unmarshal(admin.Body, &report); err != nil || digest(report.Planning) != digest(history) {
		t.Fatal("report and planning history differ", err)
	}
	if digest(e.db) != original {
		t.Fatal("planning receipt changed")
	}
}
