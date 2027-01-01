package pilot

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

// A miss must not silently fall back to the latest matching brief. Even a
// successful recovery is a read: neither billing nor receipt order changes.
func checkExactPlan(t *testing.T, e *Engine, f *planFixture, req PlanRequest, want *PlanResult) {
	t.Helper()
	before, calls := digest(e.db), f.requests.Load()
	got, err := e.LookupPlanByKey(req.PlanInput, req.Key)
	if digest(e.db) != before || f.requests.Load() != calls || e.reserved != 0 {
		t.Fatal("lookup changed stored state, reserved budget or called the planner")
	}
	if want == nil {
		if err == nil || !reflect.DeepEqual(got, PlanResult{}) {
			t.Fatal("unexpected draft on lookup miss")
		}
		for _, private := range []string{req.Key, req.Title, req.Description, "src/", "draft number"} {
			if private != "" && strings.Contains(err.Error(), private) {
				t.Fatal("lookup disclosed private request or draft content")
			}
		}
		return
	}
	expected := *want
	expected.Replayed = true
	if err != nil || !reflect.DeepEqual(got, expected) {
		t.Fatal("lookup did not return the original settled receipt", err)
	}
}

func TestGoalPlanningExactLookup(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	f.run = func(context.Context) (agent.GoalDraft, error) {
		n := int(f.requests.Load())
		draft := agent.GoalDraft{Usage: agent.Usage{Input: 100 * n, Output: 20}}
		if n == 3 {
			return draft, errors.New("planning failure")
		}
		draft.Steps = []agent.GoalStep{{Title: fmt.Sprintf("draft number %d", n)}, {Title: "Verify", DependsOn: []int{1}}}
		return draft, nil
	}
	e := openPlanning(t, t.TempDir(), f)
	first := planningRequest(t, e)
	second, failed := first, first
	second.Key, failed.Key = "second-authorization", "failed-authorization"
	one, err := e.DecomposeGoal(t.Context(), first)
	if err != nil || one.Replayed {
		t.Fatal("first authorization", err)
	}
	two, err := e.DecomposeGoal(t.Context(), second)
	if err != nil || two.Replayed || one.Cost == two.Cost || one.Steps[0].Title == two.Steps[0].Title {
		t.Fatal("second authorization", err)
	}
	if _, err := e.DecomposeGoal(t.Context(), failed); err == nil || f.requests.Load() != 3 {
		t.Fatal("expected a separate failed receipt")
	}
	current, err := e.LookupPlan(first.PlanInput)
	if err != nil || !current.Replayed || current.Steps[0].Title != two.Steps[0].Title || current.Cost != two.Cost {
		t.Fatal("ordinary lookup must return the most recent success")
	}
	checkExactPlan(t, e, f, first, &one)
	checkExactPlan(t, e, f, second, &two)
	checkExactPlan(t, e, f, failed, nil)
	for _, key := range []string{"", "short", " " + first.Key, strings.Repeat("x", 81), "unused-authorization"} {
		miss := first
		miss.Key = key
		checkExactPlan(t, e, f, miss, nil)
	}
	for _, change := range []func(*PlanRequest){
		func(r *PlanRequest) { r.Title += " edited" },
		func(r *PlanRequest) { r.Description += " edited" },
		func(r *PlanRequest) { r.Repo = "test/other" },
	} {
		miss := first
		change(&miss)
		checkExactPlan(t, e, f, miss, nil)
	}
	// Returned drafts must not expose the backing steps or dependency lists.
	copy, err := e.LookupPlanByKey(first.PlanInput, first.Key)
	if err != nil || len(copy.Steps) != 2 || len(copy.Steps[1].DependsOn) != 1 {
		t.Fatal("missing recovered steps", err)
	}
	copy.Steps[0].Title, copy.Steps[1].DependsOn[0] = "edited", 2
	checkExactPlan(t, e, f, first, &one)

	// Keep another successful receipt for this same brief after evicting
	// the first, so an accidental fuzzy lookup would return a paid draft.
	for i := 4; i <= planHistoryLimit+1; i++ {
		request := planningRequest(t, e)
		request.Key = fmt.Sprintf("more-authorizations-%d", i)
		if _, err := e.DecomposeGoal(t.Context(), request); err != nil {
			t.Fatal("filling history", i, err)
		}
	}
	checkExactPlan(t, e, f, first, nil)
	checkExactPlan(t, e, f, second, &two)
	if f.requests.Load() != planHistoryLimit+1 || len(e.db.Access.Audit) != planHistoryLimit+1 {
		t.Fatal("draft recovery created a new authorization")
	}
}

func TestGoalPlanningExactLookupScopeAfterRestart(t *testing.T) {
	dir := t.TempDir()
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, dir, f)
	planIndexFixture(t, e, "src/a.go", "src/b.go")
	req := indexedPlanningRequest(t, e)
	window := func(input PlanInput) string {
		t.Helper()
		q, err := e.PreviewPlan(input)
		if err != nil || q.ReceiptWindow == "" {
			t.Fatal("missing receipt window", err)
		}
		return q.ReceiptWindow
	}
	old := window(req.PlanInput)
	if window(req.PlanInput) != old {
		t.Fatal("preview alone changed the receipt window")
	}
	paid, err := e.DecomposeGoal(t.Context(), req)
	if err != nil || paid.Replayed || paid.Cost <= 0 {
		t.Fatal("indexed authorization", err)
	}
	req.ContextPaths = []string{"src/a.go", "src/b.go"}
	checkExactPlan(t, e, f, req, &paid)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = openPlanning(t, dir, f)
	if window(req.PlanInput) == old {
		t.Fatal("receipt window reused after restart")
	}
	// Reading a paid receipt needs neither a cached index nor a fresh
	// reservation. It must still honor today's scope and credentials.
	e.db.Knowledge = nil
	e.db.Paused, e.cfg.Budget = true, paid.Cost
	checkExactPlan(t, e, f, req, &paid)
	for _, paths := range []planPaths{nil, {"src/a.go"}, {"src/a.go", "src/c.go"}} {
		miss := req
		miss.ContextPaths = paths
		checkExactPlan(t, e, f, miss, nil)
	}
	e.cfg.Disabled = []string{req.Repo}
	checkExactPlan(t, e, f, req, nil)
	e.cfg.Disabled = nil
	e.cfg.Repos[0].Paths = []string{"src/a.go", "src/b.go"}
	checkExactPlan(t, e, f, req, nil)
	e.cfg.Repos[0].Paths = []string{"src/"}
	e.cfg.Repos[0].ExcludePaths = []string{"src/b.go"}
	checkExactPlan(t, e, f, req, nil)
	e.cfg.Repos[0].ExcludePaths = nil
	for _, key := range []string{req.Title, "src/a.go", paid.Steps[0].Title, paid.Model, paid.Provider} {
		e.SetProviderKeys(map[string]string{"other": key})
		checkExactPlan(t, e, f, req, nil)
	}
	e.SetProviderKeys(nil)
	checkExactPlan(t, e, f, req, &paid)
	if f.requests.Load() != 1 || e.db.Spent != paid.Cost || len(e.db.Access.Audit) != 1 {
		t.Fatal("recovery after restart charged the planner again")
	}
}
