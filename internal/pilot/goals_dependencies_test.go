package pilot

import (
	"encoding/json"
	"slices"
	"testing"
)

func checkGoalStep(t *testing.T, g GoalProgress, n int, done bool, direct, roots []int) {
	t.Helper()
	s := g.Steps[n-1]
	if s.Completed != done || !slices.Equal(s.WaitingOn, direct) || !slices.Equal(s.BlockedBy, roots) ||
		s.Waiting != (len(direct) > 0 && len(roots) == 0) || s.Blocked != (len(roots) > 0) {
		t.Fatalf("step %d: %+v", n, s)
	}
	body, err := json.Marshal(s)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &fields) != nil || fields["completed"] == nil ||
		(fields["waiting_on"] != nil) != (len(direct) > 0) || (fields["blocked_by"] != nil) != (len(roots) > 0) {
		t.Fatalf("step %d: invalid projection %s", n, body)
	}
}

func TestGoalDependencyDiamond(t *testing.T) {
	e := offline(t)
	p := goalPlan()
	p.Steps = []GoalStep{
		{Title: "release", DependsOn: []int{7, 3, 2}},
		{Title: "left", DependsOn: []int{5, 4}},
		{Title: "right", DependsOn: []int{6, 5}},
		{Title: "inventory"}, {Title: "shared"}, {Title: "billing", Priority: true}, {Title: "paused"},
	}
	if _, _, err := e.CreateGoal(p); err != nil || !e.step(t.Context()) {
		t.Fatal("demo workflow", err)
	}
	steps := e.GoalBoard().Goals[0].Steps
	if e.Batch([]string{steps[0].ID, steps[6].ID}, "pause") != nil ||
		e.Batch([]string{steps[3].ID, steps[4].ID}, "cancel") != nil ||
		e.Batch([]string{steps[3].ID, steps[5].ID}, "archive") != nil {
		t.Fatal("could not prepare paused and archived tasks")
	}
	g := e.GoalBoard().Goals[0]
	if g.Completed != 1 || g.Waiting != 0 || g.Blocked != 5 || !g.Steps[0].Paused || !g.Steps[5].Archived {
		t.Fatal("unexpected counts", g)
	}
	checkGoalStep(t, g, 1, false, []int{2, 3, 7}, []int{4, 5})
	checkGoalStep(t, g, 2, false, []int{4, 5}, []int{4, 5})
	checkGoalStep(t, g, 3, false, []int{5}, []int{5})
	checkGoalStep(t, g, 4, false, nil, []int{4})
	checkGoalStep(t, g, 6, true, nil, nil)
	checkGoalStep(t, g, 7, false, nil, nil)
	g.Steps[0].WaitingOn[0], g.Steps[0].BlockedBy[0] = 99, 99
	if g.Steps[0].DependsOn[0] != 2 || g.Steps[1].BlockedBy[0] != 4 {
		t.Fatal("dependency results alias another field")
	}
	// A cancelled intermediate is itself a cause, even with blocked parents.
	if err := e.Action(steps[1].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	before := e.GoalBoard().Goals[0]
	checkGoalStep(t, before, 1, false, []int{2, 3, 7}, []int{2, 4, 5})
	checkGoalStep(t, before, 2, false, nil, []int{2, 4, 5})
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	after := x.GoalBoard().Goals[0]
	if after.QueueRevision == before.QueueRevision || !accessDigest.MatchString(after.QueueRevision) || !accessDigest.MatchString(before.QueueRevision) {
		t.Fatal("queue confirmation survived restart")
	}
	after.QueueRevision = before.QueueRevision
	if digest(after) != digest(before) {
		t.Fatal("restart changed dependency projection")
	}
	if x.Action(steps[3].ID, "restore") != nil || x.Batch([]string{steps[3].ID, steps[1].ID}, "retry") != nil {
		t.Fatal("partial retry")
	}
	checkGoalStep(t, x.GoalBoard().Goals[0], 1, false, []int{2, 3, 7}, []int{5})
	if err := x.Action(steps[4].ID, "retry"); err != nil {
		t.Fatal(err)
	}
	g = x.GoalBoard().Goals[0]
	if g.Blocked != 0 || g.Waiting != 3 || g.Completed != 1 {
		t.Fatal("retry did not clear stale causes", g)
	}
	checkGoalStep(t, g, 1, false, []int{2, 3, 7}, nil)
	checkGoalStep(t, g, 3, false, []int{5}, nil)
}

func TestGoalDependencyLive(t *testing.T) {
	for _, outcome := range []string{"merged", "closed", "failed", "queued"} {
		t.Run(outcome, func(t *testing.T) {
			e, f, parent, child := contextGoal(t)
			e.cfg.Approval = true
			if !e.step(t.Context()) || parent.Status != "awaiting_approval" {
				t.Fatal("missing approval")
			}
			checkGoalStep(t, e.GoalBoard().Goals[0], 2, false, []int{1}, nil)
			if e.Decide(parent.ID, parent.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || parent.Status != "pr_open" {
				t.Fatal("missing pull request")
			}
			g := e.GoalBoard().Goals[0]
			checkGoalStep(t, g, 1, false, nil, nil)
			checkGoalStep(t, g, 2, false, []int{1}, nil)
			signal := outcome
			if outcome == "queued" {
				signal = "failed" // CI feedback with automatic retry remaining.
			} else if outcome == "failed" {
				parent.Max = parent.Attempt
			}
			f.status = taskSignal(parent, signal, "check")
			if err := e.SyncPRs(t.Context(), parent.ID); err != nil || parent.Status != outcome {
				t.Fatal(parent.Status, err)
			}
			g = e.GoalBoard().Goals[0]
			if g.Steps[0].Completed != e.dependenciesMet(child) || g.Steps[0].Completed != (outcome == "merged") {
				t.Fatal("completion diverged from dispatch")
			}
			var direct, roots []int
			if outcome != "merged" {
				direct = []int{1}
			}
			if outcome == "closed" || outcome == "failed" {
				roots = []int{1}
			}
			checkGoalStep(t, g, 1, outcome == "merged", nil, roots)
			checkGoalStep(t, g, 2, false, direct, roots)
		})
	}
}

func TestGoalDependencyScope(t *testing.T) {
	e := offline(t)
	p := goalPlan()
	if _, _, err := e.CreateGoal(p); err != nil {
		t.Fatal(err)
	}
	root := e.find(e.GoalBoard().Goals[0].Steps[1].ID)
	if err := e.Action(root.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	who := AccessEntry{Role: "viewer", ID: "scope", Scope: "selected", Repositories: []string{"demo/other"}}
	if len(e.GoalsFor(who).Goals) != 0 {
		t.Fatal("unauthorized goal")
	}
	who.Repositories = []string{p.Repo}
	root.Files = []string{"src/private/restricted.go"}
	e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	before := digest(e.db)
	g := e.GoalsFor(who).Goals[0]
	requirePrivate(t, g, p.Title, p.Description, p.Steps[1].Title, p.Steps[1].Description, root.Files[0])
	if !g.Disabled || digest(e.db) != before {
		t.Fatal("redacted progress enabled a goal or modified storage")
	}
	checkGoalStep(t, g, 4, false, []int{1}, []int{2})
}
