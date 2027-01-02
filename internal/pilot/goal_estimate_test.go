package pilot

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func goalQuote(t *testing.T, e *Engine, actor AccessEntry, p GoalRequest) GoalEstimate {
	t.Helper()
	before := digest(e.db)
	// Changes itself advances the accounting day, unlike an estimate.
	tag := e.revisionPulse.tag
	q, err := e.EstimateGoal(actor, p, "")
	if err != nil || !accessDigest.MatchString(q.PreviewID) || q.Mode != e.db.Mode || q.Base == "" || q.Steps == nil {
		t.Fatal("bad estimate", q, err)
	}
	if e.revisionPulse.tag != tag || before != digest(e.db) {
		t.Fatal("estimate changed the ledger, audit or revision")
	}
	return q
}

func TestGoalEstimateMatchesDispatch(t *testing.T) {
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	applyPolicy(t, e, `{
		"agents":{"specialists":[
			{"name":"First","enabled":true,"stage":"review","when":"first","sources":["goal"]},
			{"name":"Other","enabled":true,"stage":"review","sources":["issue"]}
		]},
		"model_routes":[
			{"source":"goal","complexity":"simple","max_attempt_usd":0.3,"main":{"model":"expensive","input_per_million_usd":6}},
			{"source":"goal","complexity":"standard","reviewer":{"model":"standard","input_per_million_usd":2}},
			{"repo":"demo/checkout","source":"goal","complexity":"complex","main":{"model":"complex","input_per_million_usd":2}},
			{"source":"manual","main":{"model":"other"}}
		]}`)
	e.dayAt(now().AddDate(0, 0, 1))
	p := goalPlan()
	// Only the full goal instruction (including milestone and description)
	// pushes this independent step above the 600-character boundary.
	p.Steps = append(p.Steps, GoalStep{Title: "check", Milestone: "verify", Description: strings.Repeat("文", 570)})
	a := AdminEntry()
	q := goalQuote(t, e, a, p)
	if q.Existing || q.Blocked != 0 || len(q.Steps) != 5 || q.Day != e.db.Day || q.Remaining != e.cfg.Daily {
		t.Fatal(q)
	}
	for i, c := range []string{"complex", "simple", "simple", "standard", "complex"} {
		if row := q.Steps[i]; row.Step != i+1 || row.Complexity != c || row.Route != []int{3, 0, 0, 2, 3}[i] {
			t.Fatalf("wrong step order or route: %+v", row)
		}
	}
	if r := q.Steps[2]; r.MatchedRoute != 1 || r.MaxAttemptUSD != .3 || math.Abs(r.AttemptUSD-.199456) > 1e-12 {
		t.Fatal("fallback or goal specialist missing", r)
	}
	// Normalization cannot reorder the caller's input or invalidate a quote.
	if !slices.Equal(p.Steps[0].DependsOn, []int{3, 2}) {
		t.Fatal("request mutated")
	}
	p.Title = "  " + p.Title
	p.Steps[0].DependsOn = []int{2, 3}
	id, created, err := e.CreateEstimatedGoal(a, p, q.Base, q.PreviewID)
	if err != nil || !created || len(e.goalSteps[id]) != len(q.Steps) {
		t.Fatal(id, created, err)
	}
	prices := e.cfg.routeEstimates()
	var total float64
	for i, job := range e.goalSteps[id] {
		if job.Source != "goal" || prices.forTask(job, false) != q.Steps[i].TaskEstimate {
			t.Fatalf("quote diverged from task %d", i+1)
		}
		total += q.Steps[i].AttemptUSD
	}
	if math.Abs(total-q.AttemptUSD) > 1e-12 || len(f.requested) != 0 || e.reserved != 0 || e.db.Spent != 0 {
		t.Fatal("wrong total or early execution", q)
	}
	_, job, ok := e.claim(t.Context())
	if !ok || job.ID != e.goalSteps[id][2].ID || e.reserved != q.Steps[2].AttemptUSD {
		t.Fatal("priority, dependencies or actual reservation changed", job.ID, e.reserved)
	}
	e.active[job.ID]()
}

func TestGoalEstimateBlockedAndReplay(t *testing.T) {
	e, _ := liveHarness(t)
	e.dayAt(now().AddDate(0, 0, 1))
	applyPolicy(t, e, `{"model_routes":[{"source":"goal","complexity":"complex","max_attempt_usd":0.01,"main":{"model":"limited"}}]}`)
	a, p := AdminEntry(), goalPlan()
	q := goalQuote(t, e, a, p)
	if q.Blocked != 1 || !q.Steps[0].Blocked || q.Steps[0].MatchedRoute != 1 || q.Steps[0].AttemptUSD <= .01 ||
		math.Abs(q.AttemptUSD-4*q.Steps[0].AttemptUSD) > 1e-12 {
		t.Fatal("missing blocked estimate", q)
	}
	before := digest(e.db)
	if id, created, err := e.CreateEstimatedGoal(a, p, q.Base, q.PreviewID); err == nil || !strings.Contains(err.Error(), "路由") ||
		created || id != "" || before != digest(e.db) {
		t.Fatal("blocked quote admitted", id, created, err)
	}
	// Legacy clients may still enqueue a blocked route. A replay creates
	// nothing, even after policy, day or available slots change.
	id, created, err := e.CreateGoalAtBase(p, q.Base)
	if err != nil || !created {
		t.Fatal(err)
	}
	e.db.Today = e.cfg.Daily
	replay := goalQuote(t, e, a, p)
	if !replay.Existing || replay.Remaining != 0 || len(replay.Steps) != 0 || replay.AttemptUSD != 0 || replay.Blocked != 0 {
		t.Fatal(replay)
	}
	before = digest(e.db)
	if got, created, err := e.CreateEstimatedGoal(a, p, q.Base, q.PreviewID); err != nil || got != id || created || before != digest(e.db) {
		t.Fatal("replay lost original goal", got, created, err)
	}
}

func TestGoalEstimateFreshness(t *testing.T) {
	e := offline(t)
	a, p := AdminEntry(), goalPlan()
	e.db.Day, e.db.Today = "2000-01-01", e.cfg.Daily
	if projected := goalQuote(t, e, a, p); projected.Day == e.db.Day || projected.Remaining != e.cfg.Daily {
		t.Fatal("preview did not project today's slots", projected)
	}
	e.dayAt(now().AddDate(0, 0, 1))
	q := goalQuote(t, e, a, p)
	stale := func() {
		t.Helper()
		before := digest(e.db)
		if id, created, err := e.CreateEstimatedGoal(a, p, "", q.PreviewID); !errors.Is(err, errGoalEstimateStale) ||
			id != "" || created || before != digest(e.db) {
			t.Fatal("stale quote accepted", id, created, err)
		}
		q = goalQuote(t, e, a, p)
	}
	p.Steps[0].Priority = false // price and task count unchanged
	stale()
	e.cfg.Repos[0].Base = "next"
	if _, err := e.EstimateGoal(a, p, q.Base); err == nil || !strings.Contains(err.Error(), "基准分支") {
		t.Fatal("wrong branch accepted")
	}
	stale()
	applyPolicy(t, e, `{"workers":3}`)
	stale()
	e.dayAt(now().AddDate(0, 0, 2))
	stale()
	if err := e.Create(p.Repo, "unrelated", ""); err != nil {
		t.Fatal(err)
	}
	if next := goalQuote(t, e, a, p); next.PreviewID != q.PreviewID || next.Remaining != q.Remaining-1 {
		t.Fatal("unrelated admission invalidated pricing", q, next)
	}
	e.db.Today = e.cfg.Daily
	if next := goalQuote(t, e, a, p); next.Remaining != 0 || next.PreviewID != q.PreviewID || len(next.Steps) != len(p.Steps) {
		t.Fatal(next)
	}
	if _, _, err := e.CreateEstimatedGoal(a, p, q.Base, q.PreviewID); err == nil || !strings.Contains(err.Error(), "额度") || len(e.db.Goals) != 0 {
		t.Fatal("latest quota ignored", err)
	}
}

func TestGoalEstimateAuthorizationAndRestart(t *testing.T) {
	e, p := offline(t), goalPlan()
	e.dayAt(now().AddDate(0, 0, 1))
	operator := reportDelegate(t, e, "operator", p.Repo)
	q := goalQuote(t, e, operator, p)
	deny := func(actor AccessEntry, input GoalRequest, want error) {
		t.Helper()
		if got, err := e.EstimateGoal(actor, input, ""); !errors.Is(err, want) || got.PreviewID != "" || len(got.Steps) != 0 {
			t.Fatal("unauthorized estimate", got, err)
		}
		if id, created, err := e.CreateEstimatedGoal(actor, input, q.Base, q.PreviewID); !errors.Is(err, want) || id != "" || created {
			t.Fatal("unauthorized confirmation", id, created, err)
		}
	}
	deny(reportDelegate(t, e, "viewer", p.Repo), p, ErrGoalQueueForbidden)
	other := p
	other.Repo = "demo/other"
	deny(operator, other, ErrGoalQueueForbidden)
	if _, _, err := e.CreateEstimatedGoal(AdminEntry(), p, q.Base, q.PreviewID); !errors.Is(err, errGoalEstimateStale) {
		t.Fatal("quote reusable across actors", err)
	}
	restart := func() {
		t.Helper()
		cfg := e.defaults
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		x, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { x.Close() })
		e = x
	}
	restart()
	if _, _, err := e.CreateEstimatedGoal(operator, p, q.Base, q.PreviewID); !errors.Is(err, errGoalEstimateStale) {
		t.Fatal("uncommitted quote survived restart", err)
	}
	q = goalQuote(t, e, operator, p)
	id, created, err := e.CreateEstimatedGoal(operator, p, q.Base, q.PreviewID)
	if err != nil || !created {
		t.Fatal(id, err)
	}
	restart()
	if got, created, err := e.CreateEstimatedGoal(operator, p, q.Base, q.PreviewID); err != nil || created || got != id {
		t.Fatal("lost committed receipt", got, created, err)
	}
	if err := e.RevokeToken(operator.ID); err != nil {
		t.Fatal(err)
	}
	deny(operator, p, ErrAccountCredentials)
}

func TestGoalEstimateValidationAndRollback(t *testing.T) {
	e, a, p := offline(t), AdminEntry(), goalPlan()
	e.cfg.Repos[0].ExcludePaths = []string{"checkout/private/"}
	p.Steps[1].Description = "update checkout/private/hidden.go"
	if _, err := e.EstimateGoal(a, p, ""); !errors.Is(err, errTaskPathScope) {
		t.Fatal("excluded path accepted", err)
	}
	p = goalPlan()
	q := goalQuote(t, e, a, p)
	e.path = filepath.Join(e.cfg.Data, "missing", "state.json")
	if id, created, err := e.CreateEstimatedGoal(a, p, q.Base, q.PreviewID); !errors.Is(err, ErrGoalEstimateUnavailable) || created || id != "" {
		t.Fatal("failed write reported success", id, created, err)
	}
	if len(e.db.Goals)+len(e.db.Tasks)+len(e.goalTasks)+len(e.goalSteps)+e.db.Today != 0 {
		t.Fatal("partial goal after write failure")
	}
	if _, err := e.EstimateGoal(a, p, ""); !errors.Is(err, ErrGoalEstimateUnavailable) {
		t.Fatal("quote issued after storage failure", err)
	}
}
