package pilot

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestPlannerDailyLimitAfterRepeatedSettlements(t *testing.T) {
	// Each call costs (600 + 200*2) / 1e6. After 30 calls the next
	// reservation costs (10848 + 1024*2) / 1e6, exactly the last $0.012896.
	// Repeated addition can put the ledger more than two ULPs above $0.03.
	run := func(context.Context) (agent.GoalDraft, error) {
		return agent.GoalDraft{
			Steps: []agent.GoalStep{{Title: "Design"}, {Title: "Implement", DependsOn: []int{1}}},
			Usage: agent.Usage{Input: 600, Output: 200},
		}, nil
	}
	for _, tc := range []struct {
		name    string
		daily   float64
		allowed bool
	}{
		{"exact", .042896, true},
		{"short_one_microdollar", .042895, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			model := &planFixture{recorder: f, run: run}
			e.models = model
			applyPolicy(t, e, fmt.Sprintf(`{"agents":{"planner":{"enabled":true,"model":"planner","context_kib":8,
				"max_tokens":1024,"input_per_million_usd":1,"output_per_million_usd":2,"daily_usd":%.6f}}}`, tc.daily))
			input := PlanInput{Repo: e.cfg.Repos[0].Name, GoalBrief: agent.GoalBrief{Title: "Check planner allowance"}}
			quote, err := e.PreviewPlan(input)
			if err != nil || quote.Estimate != .012896 {
				t.Fatal("unexpected initial quote", quote, err)
			}
			req := PlanRequest{PlanInput: input, Revision: quote.Revision, Confirm: true}
			for i := 1; i <= 30; i++ {
				req.Key = fmt.Sprintf("planner-daily-%02d", i)
				result, err := e.DecomposeGoal(t.Context(), req)
				if err != nil || result.Replayed || result.Estimated || result.Cost != .001 {
					t.Fatalf("settlement %d: %+v, %v", i, result, err)
				}
			}
			if model.requests.Load() != 30 {
				t.Fatal("expected 30 distinct paid requests")
			}
			restarted, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			for _, env := range []struct {
				name  string
				e     *Engine
				model *planFixture
			}{
				{"live", e, model},
				{"restart", restarted, &planFixture{recorder: f, run: run}},
			} {
				t.Run(env.name, func(t *testing.T) {
					e := env.e
					e.models = env.model
					check := func(cost float64, count int) {
						t.Helper()
						if e.db.Spent != cost || e.db.RepoSpend[input.Repo] != cost || e.db.RoleSpend["planner"] != cost {
							t.Fatalf("want %.17g, got %.17g / %.17g / %.17g", cost, e.db.Spent, e.db.RepoSpend[input.Repo], e.db.RoleSpend["planner"])
						}
						if e.reserved != 0 || len(e.db.Plans) != count || e.cfg.team().Planner.DailyUSD != tc.daily {
							t.Fatal("unexpected holds, receipts or planner limit", e.reserved, len(e.db.Plans), e.cfg.team().Planner.DailyUSD)
						}
					}
					check(.03, 30)
					before := env.model.requests.Load()
					next, err := e.PreviewPlan(input)
					if !tc.allowed {
						if err == nil || !strings.Contains(err.Error(), "剩余预算不足") || env.model.requests.Load() != before {
							t.Fatal("one microdollar short should block before dispatch", next, err)
						}
						check(.03, 30)
						return
					}
					if err != nil || next.Estimate != quote.Estimate {
						t.Fatalf("planner spent %.17g, quote %.17g, limit %.17g: %v", e.db.RoleSpend["planner"], quote.Estimate, tc.daily, err)
					}
					req := PlanRequest{PlanInput: input, Revision: next.Revision, Key: "planner-daily-31", Confirm: true}
					result, err := e.DecomposeGoal(t.Context(), req)
					if err != nil || result.Replayed || result.Estimated || result.Cost != .001 || env.model.requests.Load() != before+1 {
						t.Fatal("expected one additional settlement", result, err)
					}
					check(.031, 31)
				})
			}
		})
	}
}

func TestDailySpendIsolationAndRollover(t *testing.T) {
	e, _ := liveHarness(t)
	day := now().AddDate(0, 0, 2)
	e.dayAt(day)
	const repo = "demo/checkout"
	for range 1000 {
		e.bookSpend("Demo/Checkout", .001)
		e.bookRoleSpend("main", .001)
		e.bookSpend("demo/another", .002)
		e.bookRoleSpend("reviewer", .002)
	}
	if e.db.Spent != 3 || e.db.RepoSpend[repo] != 1 || e.db.RoleSpend["main"] != 1 ||
		e.db.RepoSpend["demo/another"] != 2 || e.db.RoleSpend["reviewer"] != 2 {
		t.Fatal("daily sums drifted or mixed", e.db.Spent, e.db.RepoSpend, e.db.RoleSpend)
	}
	// A migration can restore a larger persisted balance. It must win,
	// even for a slot where the running sum was already initialized.
	e.db.Spent, e.db.RepoSpend[repo], e.db.RoleSpend["main"] = 11, 9, 9
	for range 4 {
		e.bookSpend(repo, 1e-15)
		e.bookRoleSpend("main", 1e-15)
	}
	if e.db.Spent != 11.000000000000004 || e.db.RepoSpend[repo] != 9.000000000000004 || e.db.RoleSpend["main"] != 9.000000000000004 {
		t.Fatal("lost sub-unit charges or replaced the stored balance")
	}
	e.dayAt(day.Add(24 * time.Hour))
	e.bookSpend(repo, 1)
	e.bookRoleSpend("main", 1)
	// Three amounts smaller than half a step together move the total.
	for range 3 {
		e.bookSpend(repo, 5e-17)
		e.bookRoleSpend("main", 5e-17)
	}
	want := math.Nextafter(1, 2)
	if e.db.Spent != want || e.db.RepoSpend[repo] != want || e.db.RoleSpend["main"] != want ||
		len(e.db.RepoSpend) != 1 || len(e.db.RoleSpend) != 1 {
		t.Fatal("lost tiny charges or carried the old day forward", e.db.Spent, e.db.RepoSpend, e.db.RoleSpend)
	}
}

func TestDailySpendTaskRestart(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	at := now()
	e.dayAt(at)
	for range 18 {
		rec := CallRecord{Time: at, Name: "主 Agent", Stage: "code", Attempt: 1, Cost: .004, Status: "ok"}
		e.bookSpend(task.Repo, rec.Cost)
		e.appendCall(task, rec)
	}
	want := float64(len(task.Calls)) * .004
	if task.Cost != want || e.db.Spent != want {
		t.Errorf("task total %.17g, global %.17g, want %.17g", task.Cost, e.db.Spent, want)
	}
	task.Status, task.Attempt = "failed", 1
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	restarted, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	for _, spent := range []float64{restarted.db.Spent, restarted.db.RepoSpend[task.Repo]} {
		if spent != want || !canReserveDaily(spent, .038688, .110688) || canReserveDaily(spent, .038688, .110687) {
			t.Fatalf("restored %.17g, want %.17g and exact remaining budget", spent, want)
		}
	}
}

func TestDailySpendRejectsOverflowInCallHistory(t *testing.T) {
	day := now()
	for _, at := range []time.Time{day, day.Add(-24 * time.Hour)} {
		e := &Engine{db: State{Day: day.Format(time.DateOnly)}}
		rec := CallRecord{Time: at, Estimated: true, Cost: 1e308}
		e.db.Tasks = []*Task{{Repo: "demo/checkout", Created: day, Calls: []CallRecord{rec, rec}}}
		if e.restoreRepoSpend() == nil {
			t.Fatalf("accepted non-finite aggregate for %v", at)
		}
	}
}
