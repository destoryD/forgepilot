package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func (*planFixture) GoalPromptBytes(brief agent.GoalBrief) (int, error) {
	return new(agent.Client).GoalPromptBytes(brief)
}

func planIndexFixture(t *testing.T, e *Engine, names ...string) RepoIndex {
	t.Helper()
	repo := e.cfg.Repos[0]
	snap := forge.Snapshot{SHA: strings.Repeat("a", 40), Files: map[string]string{}}
	for _, name := range names {
		snap.Files[name] = "package sample\nfunc PrivateSymbol() {}"
	}
	index, err := buildIndex(t.Context(), repo, snap)
	if err != nil {
		t.Fatal(err)
	}
	e.db.Knowledge = map[string]RepoIndex{repo.Name: index}
	return index
}

func indexedPlanningRequest(t *testing.T, e *Engine) PlanRequest {
	t.Helper()
	req := planningRequest(t, e)
	req.ContextPaths = []string{"src/b.go", "src/a.go"}
	q, err := e.PreviewPlan(req.PlanInput)
	if err != nil || q.PlanIndexPreview == nil || q.PromptBytes == 0 || q.PromptBytes > agent.GoalContextKiB*1024 ||
		!slices.Equal(q.ContextPaths, []string{"src/a.go", "src/b.go"}) || req.ContextPaths[0] != "src/b.go" {
		t.Fatal("wrong selection or caller input mutated", q, err)
	}
	q.ContextPaths[0] = "mutated"
	if req.ContextPaths[1] != "src/a.go" {
		t.Fatal("quote aliases the caller's request")
	}
	req.Revision, req.ContextConfirmed = q.Revision, true
	return req
}

func TestGoalPlanIndexCompatibility(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	planIndexFixture(t, e, "src/a.go", "src/b.go")
	plain := planningRequest(t, e)
	q, err := e.PreviewPlan(plain.PlanInput)
	legacy := json.RawMessage(`{"repo":"test/project","title":"private request title","description":"do not put the brief into history"}`)
	oldQuote := digest([]any{"goal-plan-v1", legacy, q.Provider, q.Model, q.Estimate, e.started, e.db.Day, e.revision()})
	want := digest([]any{"goal-plan-v2", legacy, q.Provider, q.Model, q.Estimate, e.started, e.db.Day, e.revision(), q.ReceiptWindow})
	raw, _ := json.Marshal(plain.PlanInput)
	if err != nil || q.PlanIndexPreview != nil || !accessDigest.MatchString(q.ReceiptWindow) || q.Revision != want || !bytes.Equal(raw, legacy) {
		t.Fatal("text-only quote changed", q, err)
	}
	legacyReq := plain
	legacyReq.Revision = oldQuote
	if _, err := e.DecomposeGoal(t.Context(), legacyReq); err == nil || f.requests.Load() != 0 {
		t.Fatal("old quote authorized a new charge")
	}
	invalid := plain
	invalid.ContextConfirmed = true
	if _, err := e.DecomposeGoal(t.Context(), invalid); err == nil {
		t.Fatal("confirmation without selection was accepted")
	}
	bypass := plain
	bypass.GoalBrief, err = plain.GoalBrief.WithIndexPaths([]string{"src/a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DecomposeGoal(t.Context(), bypass); err == nil || len(e.db.Plans) != 0 || f.requests.Load() != 0 {
		t.Fatal("private model payload bypassed authorization")
	}
	if _, err := e.DecomposeGoal(t.Context(), plain); err != nil || e.db.Plans[0].Request != digest(legacy) {
		t.Fatal("legacy receipt changed", err)
	}
	if got, err := e.DecomposeGoal(t.Context(), legacyReq); err != nil || !got.Replayed || f.requests.Load() != 1 {
		t.Fatal("retained receipt not recovered by original key", err)
	}
	req := indexedPlanningRequest(t, e)
	indexed, err := e.PreviewPlan(req.PlanInput)
	if err != nil || q.Estimate != indexed.Estimate || q.Revision == indexed.Revision {
		t.Fatal("unexpected cost or unsigned selection", err)
	}
	if _, err := e.LookupPlan(req.PlanInput); err == nil {
		t.Fatal("lookup confused text-only and indexed drafts")
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 {
		t.Fatal("same key accepted a different selection")
	}
}

func TestGoalPlanIndexAdmission(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	names := []string{"src/a.go", "src/b.go", "src/c.go", "src/a.jks", "src/other-model-key.go", "src/ghp_123456789012345.go"}
	for i := range 7 {
		names = append(names, "src/"+string(rune('a'+i))+strings.Repeat("&", 230)+".go")
	}
	idx := planIndexFixture(t, e, names...)
	req := indexedPlanningRequest(t, e)
	e.SetProviderKeys(map[string]string{"other": "other-model-key"})
	deny := func(bad PlanRequest) {
		t.Helper()
		if _, err := e.DecomposeGoal(t.Context(), bad); err == nil || strings.Contains(err.Error(), "src/") || strings.Contains(err.Error(), "other-model-key") {
			t.Fatal("unsafe admission or error", err)
		}
	}
	for _, paths := range [][]string{
		{}, {"src/b.go", "src/b.go"}, {"src/absent.go"}, {"src/a.jks"}, {"../src/a.go"}, {"src/other-model-key.go"},
		{"src/ghp_123456789012345.go"}, {"outside/private.go"}, names[6:],
	} {
		bad := req
		bad.ContextPaths = paths
		_, err := e.PreviewPlan(bad.PlanInput)
		if err == nil || len(paths) == 7 && !strings.Contains(err.Error(), "8 KiB") {
			t.Fatal("invalid paths or encoded size allowed", err)
		}
		deny(bad)
	}
	bad := req
	bad.ContextConfirmed = false
	deny(bad)
	bad = req
	bad.ContextPaths = []string{"src/c.go"}
	deny(bad)
	bad.Title = "do not transmit other-model-key"
	if _, err := e.PreviewPlan(bad.PlanInput); err == nil {
		t.Fatal("other provider credential allowed in text")
	}
	for _, edit := range []func(*RepoIndex){
		func(x *RepoIndex) { x.SHA = strings.Repeat("b", 40) },
		func(x *RepoIndex) { x.IndexedAt = x.IndexedAt.Add(time.Second) },
		func(x *RepoIndex) { x.Truncated = !x.Truncated },
		func(x *RepoIndex) { x.Scope = strings.Repeat("0", 64) },
		func(x *RepoIndex) { x.Files = nil },
	} {
		stale := idx
		edit(&stale)
		e.db.Knowledge[req.Repo] = stale
		deny(req)
	}
	delete(e.db.Knowledge, req.Repo)
	deny(req)
	e.cfg.Repos[0].ExcludePaths = []string{"src/a.go"}
	stale := idx
	stale.Scope = indexScope(e.cfg.Repos[0])
	e.db.Knowledge[req.Repo] = stale
	if _, err := e.PreviewPlan(req.PlanInput); err == nil {
		t.Fatal("a matching index scope bypassed active exclusion rules")
	}
	deny(req)
	e.cfg.Repos[0].ExcludePaths = nil
	e.db.Knowledge[req.Repo] = idx
	e.cfg.Repos[0].DailyUSD = 1e-8
	if _, err := e.PreviewPlan(req.PlanInput); err == nil {
		t.Fatal("missing repository budget check")
	}
	deny(req)
	e.cfg.Repos[0].DailyUSD = 4
	if f.requests.Load() != 0 || e.db.Spent != 0 || e.reserved != 0 || len(e.db.Plans) != 0 || e.db.Access != nil && len(e.db.Access.Audit) != 0 {
		t.Fatal("rejection left a bill, reservation, audit event or consumed key")
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err != nil || f.requests.Load() != 1 {
		t.Fatal("valid original request failed after rejected attempts", err)
	}
}

func TestGoalPlanIndexReplayAfterRestart(t *testing.T) {
	dir := t.TempDir()
	f := &planFixture{recorder: &recorder{}, run: func(context.Context) (agent.GoalDraft, error) {
		return agent.GoalDraft{Usage: agent.Usage{Input: 100, Output: 50}, Steps: []agent.GoalStep{
			{Title: "inspect src/a.go", Description: "check returned value", Milestone: "release-stage"},
		}}, nil
	}}
	e := openPlanning(t, dir, f)
	planIndexFixture(t, e, "src/a.go", "src/b.go")
	req := indexedPlanningRequest(t, e)
	first, err := e.DecomposeGoal(t.Context(), req)
	if err != nil || first.Replayed || first.Steps[0].Title != "inspect src/a.go" || first.Cost <= 0 {
		t.Fatal(first, err)
	}
	req.ContextPaths = []string{"src/a.go", "src/b.go"}
	q, err := e.PreviewPlan(req.PlanInput)
	if err != nil || q.Revision != req.Revision {
		t.Fatal("path order changed the quote")
	}
	// Evict the knowledge cache. Only the model's own draft may repeat a
	// path. Neither selection metadata nor the other path should persist.
	e.db.Knowledge = nil
	if e.save() != nil || e.Close() != nil {
		t.Fatal("failed to save test volume")
	}
	raw, err := os.ReadFile(e.path)
	if err != nil || !bytes.Contains(raw, []byte("inspect src/a.go")) {
		t.Fatal("lost original draft", err)
	}
	for _, hidden := range []string{"context_paths", "prompt_bytes", "context_confirmed", "src/b.go", req.Key, req.Title, req.Description, req.Revision} {
		if bytes.Contains(raw, []byte(hidden)) {
			t.Fatal("selection or request was persisted")
		}
	}
	e = openPlanning(t, dir, f)
	e.db.Paused, e.cfg.Budget = true, first.Cost
	check := func(allowed bool) {
		t.Helper()
		lookup, lookupErr := e.LookupPlan(req.PlanInput)
		retry, retryErr := e.DecomposeGoal(t.Context(), req)
		if allowed {
			if lookupErr != nil || retryErr != nil || !lookup.Replayed || !retry.Replayed || lookup.Steps[0].Title != first.Steps[0].Title || retry.Cost != first.Cost {
				t.Fatal("lost receipt after restart or cache eviction", lookupErr, retryErr)
			}
		} else if lookupErr == nil || retryErr == nil || len(lookup.Steps)+len(retry.Steps) != 0 {
			t.Fatal("lost access but retained draft visibility")
		}
		if f.requests.Load() != 1 || len(e.db.Plans) != 1 || e.db.Spent != first.Cost || len(e.db.Access.Audit) != 1 {
			t.Fatal("replay or denial billed again")
		}
	}
	check(true)
	for _, key := range []string{"src/b.go", "check returned value", "release-stage", "inspect src/a.go"} {
		e.SetProviderKeys(map[string]string{"other": key})
		check(false)
	}
	e.SetProviderKeys(nil)
	e.cfg.Disabled = []string{req.Repo}
	check(false)
	e.cfg.Disabled = nil
	e.cfg.Repos[0].Base = "stable"
	check(false)
	e.cfg.Repos[0].Base = "main"
	e.cfg.Repos[0].Paths = []string{"src/a.go", "src/b.go"} // still includes both names
	check(false)
	e.cfg.Repos[0].Paths = []string{"src/"}
	e.cfg.Repos[0].ExcludePaths = []string{"src/b.go"}
	check(false)
	e.cfg.Repos[0].ExcludePaths = nil
	check(true)
}

func TestGoalPlanIndexRevocationDuringCall(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	f := &planFixture{recorder: &recorder{}, run: func(ctx context.Context) (agent.GoalDraft, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return agent.GoalDraft{}, ctx.Err()
		}
		return agent.GoalDraft{Usage: agent.Usage{Input: 100, Output: 10}, Steps: []agent.GoalStep{{Title: "inspect src/a.go"}}}, nil
	}}
	e := openPlanning(t, t.TempDir(), f)
	planIndexFixture(t, e, "src/a.go", "src/b.go")
	req := indexedPlanningRequest(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := e.DecomposeGoal(ctx, req); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("planner did not start", err)
	case <-time.After(5 * time.Second):
		t.Fatal("planner did not start")
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 {
		t.Fatal("duplicate concurrent generation")
	}
	e.mu.Lock()
	e.cfg.Repos[0].ExcludePaths = []string{"src/a.go"}
	e.mu.Unlock()
	close(release)
	if err := <-done; err == nil || strings.Contains(err.Error(), "src/") || e.db.Spent <= 0 || e.db.Plans[0].Estimated ||
		len(e.db.Plans[0].Steps) != 0 || e.db.Plans[0].Call.Status != "failed" {
		t.Fatal("revoked draft was returned or stored, or measured cost was lost", err)
	}
	e.cfg.Repos[0].ExcludePaths = nil
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 || e.reserved != 0 {
		t.Fatal("failed request auto retried")
	}
}

func TestGoalPlanTextCrossProviderCredentials(t *testing.T) {
	const other = "private-secondary"
	pool, err := agent.NewKeyPool("private-primary", []string{other})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []agent.GoalStep{
		{Title: "Check " + other},
		{Title: "Check", Description: other},
		{Title: "Check", Milestone: other},
	} {
		f := &planFixture{recorder: &recorder{}, run: func(context.Context) (agent.GoalDraft, error) {
			return agent.GoalDraft{Usage: agent.Usage{Input: 100, Output: 10}, Steps: []agent.GoalStep{step}}, nil
		}}
		e := openPlanning(t, t.TempDir(), f)
		req := planningRequest(t, e)
		bad := req
		bad.Description = "With " + other
		q, err := e.PreviewPlan(bad.PlanInput)
		if err != nil {
			t.Fatal(err)
		}
		bad.Revision = q.Revision
		e.SetProviderPools(map[string]*agent.KeyPool{"other": pool})
		if _, err := e.PreviewPlan(bad.PlanInput); err == nil || strings.Contains(err.Error(), other) {
			t.Fatal("a second provider's pool key passed text-only preview")
		}
		if _, err := e.DecomposeGoal(t.Context(), bad); err == nil || strings.Contains(err.Error(), other) || f.requests.Load() != 0 ||
			len(e.db.Plans) != 0 || e.db.Spent != 0 || e.reserved != 0 {
			t.Fatal("a credential passed admission with a previously valid quote")
		}
		for range 2 {
			draft, err := e.DecomposeGoal(t.Context(), req)
			if err == nil || strings.Contains(err.Error(), other) || len(draft.Steps) != 0 || f.requests.Load() != 1 {
				t.Fatal("unsafe model output accepted or retried")
			}
		}
		if len(e.db.Plans) != 1 || e.db.Plans[0].Call.Status != "failed" || len(e.db.Plans[0].Steps) != 0 ||
			e.db.Plans[0].Estimated || e.db.Spent <= 0 || e.db.Spent != e.db.Plans[0].Call.Cost {
			t.Fatal("unsafe model output stored or measured charge lost")
		}
		raw, err := os.ReadFile(e.path)
		if err != nil || bytes.Contains(raw, []byte(other)) {
			t.Fatal("credential was persisted")
		}
	}
}
