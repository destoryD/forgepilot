package pilot

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"forgepilot/internal/agent"
)

func TestGoalUsageSettledCost(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Daily, e.cfg.Budget = 100, 3000
	e.cfg.InputPrice, e.cfg.OutputPrice = 400.5, 1201.5
	profile := agent.Profile{ContextKiB: 64, MaxTokens: 2048}
	e.cfg.Team = &AgentTeam{Main: profile, Reviewer: profile, Planner: OptionalAgent{Enabled: true, Profile: profile}}
	req := GoalRequest{Repo: "demo/checkout", Title: "Account for every step"}
	for i := range 23 {
		req.Steps = append(req.Steps, GoalStep{Title: fmt.Sprintf("Step %d", i+1)})
	}
	id, _, err := e.CreateGoal(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := reportDelegate(t, e, "viewer", req.Repo)
	// A matching total keeps the original nine-field response.
	readGoalUsage(t, e, reader, id, "")

	at := now().UTC().AddDate(0, 0, 1)
	path := e.cfg.route(false)
	usage := agent.Usage{Input: 48001, Output: 1860}
	var legacy float64
	for _, task := range e.goalSteps[id] {
		task.Attempt, task.Status = 1, "failed"
		for _, r := range []role{path.before[0], path.writer, path.after[0]} {
			rec := CallRecord{Attempt: 1, Stage: r.stage, Name: r.name, Status: "ok", Usage: usage, Cost: r.cost(usage)}
			if rec.Cost != 21.4591905 {
				t.Fatal("wrong fixture price", rec.Cost)
			}
			e.settleChargeLocked(task.ID, task.Repo, &rec, r.callEstimate(), at)
			e.appendCall(task, rec)
		}
		legacy += task.Cost
	}
	e.goalSteps[id][0].Archived = true
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	want := e.db.Spent
	// 69 charges total exactly $1480.6841445 in decimal. Only the
	// original ordered addition of step totals loses the rounding tie.
	if want != e.db.RepoSpend[req.Repo] || want == legacy ||
		math.Round(math.Nextafter(want*1e6, math.Inf(1))) != 1480684145 {
		t.Fatalf("fixture spent %.17g, legacy %.17g", want, legacy)
	}
	check := func(engine *Engine, actor AccessEntry) {
		t.Helper()
		tag := actor.ViewTag(engine.revisionPulse.tag)
		old := `"goal_usage.` + digest([]any{tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, engine.db.Day, id}) + `"`
		v, err := engine.GoalUsageView(actor, id, "")
		var fields struct {
			Cost    float64     `json:"cost_usd"`
			Settled float64     `json:"settled_cost_usd"`
			Tasks   []usageTask `json:"tasks"`
		}
		if err != nil || json.Unmarshal(v.Body, &fields) != nil || len(fields.Tasks) != 23 ||
			fields.Cost != legacy || fields.Settled != want {
			t.Fatalf("legacy %.17g, settled %.17g, ledger %.17g, error %v", fields.Cost, fields.Settled, want, err)
		}
		oldBoard := `"goals.` + digest([]any{tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, engine.db.Day, false, ""}) + `"`
		b, err := engine.GoalView(actor, oldBoard)
		var board GoalBoard
		if err != nil || b.ETag == oldBoard || json.Unmarshal(b.Body, &board) != nil || len(board.Goals) != 1 ||
			board.Goals[0].Cost != want || len(board.Goals[0].Steps) != 23 || !board.Goals[0].Steps[0].Archived {
			t.Fatal("board omitted the archived charge or reused its legacy total", err)
		}
		var ordered float64
		for _, step := range fields.Tasks {
			if len(step.Calls) != 3 {
				t.Fatal("lost retained calls")
			}
			ordered += step.Cost
		}
		if ordered != fields.Cost {
			t.Fatal("original client would reject the ordered sum")
		}
		if fresh, err := engine.GoalUsageView(actor, id, old); err != nil || fresh.Body == nil || fresh.ETag != v.ETag || fresh.ETag == old {
			t.Fatal("retained old goal usage validator", err)
		}
		if cached, err := engine.GoalUsageView(actor, id, v.ETag); err != nil || cached.Body != nil || cached.ETag != v.ETag {
			t.Fatal("new goal usage validator not reusable", err)
		}
	}
	check(e, AdminEntry())
	check(e, reader)
	restarted, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	check(restarted, reader)
}

func TestGoalUsageDownwardCorrection(t *testing.T) {
	e, _ := liveHarness(t)
	id, _, err := e.CreateGoal(goalPlan())
	if err != nil {
		t.Fatal(err)
	}
	// Old steps may have lifetime costs but no retained receipts. Even
	// when both amounts display identically, publish the exact correction.
	var ordered float64
	for i, amount := range []float64{.1, .2, .3} {
		e.goalSteps[id][i].Cost = amount
		ordered += amount
	}
	v, err := e.GoalUsageView(AdminEntry(), id, "")
	var got goalUsageView
	if err != nil || json.Unmarshal(v.Body, &got) != nil || got.Cost != ordered ||
		got.SettledCost != .6 || got.SettledCost >= got.Cost || e.GoalBoard().Goals[0].Cost != .6 {
		t.Fatal("lost downward correction", got.Cost, got.SettledCost, err)
	}
}
