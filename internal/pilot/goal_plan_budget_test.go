package pilot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func planBudgetFixture(t *testing.T, global, repo float64, planner string) (*Engine, *planFixture, PlanInput) {
	t.Helper()
	e, f := liveHarness(t)
	model := &planFixture{recorder: f}
	e.models = model
	// Keep writing and review inexpensive so the ordinary workflow can fit
	// below the cost of one independent decomposition.
	applyPolicy(t, e, fmt.Sprintf(`{"daily_usd":%g,"input_per_million_usd":0.01,"output_per_million_usd":0.01,
		"agents":{"planner":{"enabled":true,"model":"private-planner","context_kib":8,
		"input_per_million_usd":2,"output_per_million_usd":10%s}}}`, global, planner))
	e.cfg.Repos[0].DailyUSD = repo
	if err := e.cfg.Validate(); err != nil {
		t.Fatal("ordinary workflow must remain legal", err)
	}
	e.dayAt(now().AddDate(0, 0, 1))
	return e, model, PlanInput{Repo: e.cfg.Repos[0].Name, GoalBrief: agent.GoalBrief{Title: "Private brief"}}
}

func TestGoalPlanningFixedLimits(t *testing.T) {
	for _, tc := range []struct {
		name, planner string
		global, repo  float64
		block, amount string
	}{
		{"ordinary-only", `,"attempt_usd":0.05`, 1, 0, "规划角色单次", "0.062656"},
		{"attempt-short", `,"attempt_usd":0.062655`, 1, 0, "规划角色单次", "0.062656"},
		{"global-short", "", .062655, 0, "全局每日", "0.062656"},
		{"repo-short", "", 1, .062655, "仓库每日", "0.062656"},
		{"planner-short", `,"daily_usd":0.062655`, 1, 0, "规划角色每日", "0.062656"},
		{"cache-price", `,"cache_write_per_million_usd":5,"attempt_usd":0.08`, 1, 0, "规划角色单次", "0.0952"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, model, input := planBudgetFixture(t, tc.global, tc.repo, tc.planner)
			if tc.name == "ordinary-only" && e.cfg.route(false).before[0].estimate() != .042176 {
				t.Fatal("wrong ordinary planner reserve")
			}
			// A fixed limit cannot be cured by waiting, even if a more
			// general budget also happens to be fully committed today.
			if tc.name == "planner-short" {
				e.bookSpend(input.Repo, tc.global)
				e.bookRoleSpend("main", tc.global)
			}
			before := digest(e.db)
			q, err := e.PreviewPlan(input)
			if err == nil || q != (PlanQuote{}) || !strings.Contains(err.Error(), "超过"+tc.block+"预算上限") ||
				!strings.Contains(err.Error(), "$"+tc.amount) || strings.Count(err.Error(), "$") != 1 ||
				!strings.Contains(err.Error(), "提高") || strings.Contains(err.Error(), "等待") || strings.Contains(strings.ToLower(err.Error()), "private") {
				t.Fatal("missing or misleading fixed limit", q, err)
			}
			if digest(e.db) != before || e.reserved != 0 || model.requests.Load() != 0 {
				t.Fatal("declined preview changed the ledger or dispatched")
			}
		})
	}
}

func TestGoalPlanningPrimaryQuote(t *testing.T) {
	for _, tc := range []struct {
		name, planner string
		estimate      float64
	}{
		{"exact-all-limits", `,"attempt_usd":0.062656,"daily_usd":0.062656`, .062656},
		{"explicit", `,"max_tokens":1024`, .031936},
		{"capped", `,"max_tokens":8192`, .062656},
		{"high-cache", `,"cache_read_per_million_usd":5`, .0952},
		{"no-fallback", `,"fallback":{"model":"private-backup","input_per_million_usd":5,"output_per_million_usd":11}`, .062656},
	} {
		t.Run(tc.name, func(t *testing.T) {
			global, repo := 1.0, 0.0
			if tc.name == "exact-all-limits" {
				global, repo = tc.estimate, tc.estimate
			}
			e, model, input := planBudgetFixture(t, global, repo, tc.planner)
			q, err := e.PreviewPlan(input)
			if err != nil || q.Model != "private-planner" || q.Estimate != tc.estimate || model.requests.Load() != 0 || e.db.Spent != 0 {
				t.Fatal(q, err)
			}
		})
	}
}

func TestGoalPlanningRemainingLimits(t *testing.T) {
	for _, scope := range []string{"全局", "仓库", "规划角色"} {
		for _, limit := range []float64{.063855, .063856} {
			t.Run(fmt.Sprintf("%s-%g", scope, limit), func(t *testing.T) {
				global, repo, planner := 1.0, 0.0, ""
				switch scope {
				case "全局":
					global = limit
				case "仓库":
					repo = limit
				case "规划角色":
					planner = fmt.Sprintf(`,"daily_usd":%g`, limit)
				}
				e, model, input := planBudgetFixture(t, global, repo, planner)
				q, err := e.PreviewPlan(input)
				if err != nil || q.Estimate != .062656 {
					t.Fatal(q, err)
				}
				next := PlanRequest{PlanInput: input, Revision: q.Revision, Key: "planning-budget-second", Confirm: true}
				// Ask again during an actual reservation, before settlement.
				var previewErr, submitErr error
				model.run = func(ctx context.Context) (agent.GoalDraft, error) {
					_, previewErr = e.PreviewPlan(input)
					_, submitErr = e.DecomposeGoal(ctx, next)
					return agent.GoalDraft{Steps: []agent.GoalStep{{Title: "Design"}}, Usage: agent.Usage{Input: 200, Output: 80}}, nil
				}
				first := next
				first.Key = "planning-budget-first"
				if _, err := e.DecomposeGoal(t.Context(), first); err != nil {
					t.Fatal(err)
				}
				check := func(err error) {
					t.Helper()
					if err == nil || !strings.Contains(err.Error(), scope+"今日剩余预算不足") ||
						!strings.Contains(err.Error(), "$0.062656") || strings.Count(err.Error(), "$") != 1 ||
						!strings.Contains(err.Error(), "等待") || !strings.Contains(err.Error(), "UTC") || PlanRejectionCode(err) != "" {
						t.Fatal("missing recheck guidance", err)
					}
				}
				check(previewErr)
				check(submitErr)
				// The first call settled for $0.0012. The second estimate
				// now fits exactly or misses by one microdollar.
				after, err := e.PreviewPlan(input)
				if limit == .063855 {
					check(err)
					_, err = e.DecomposeGoal(t.Context(), next)
					check(err)
				} else if err != nil || after.Estimate != q.Estimate {
					t.Fatal(after, err)
				}
				if model.requests.Load() != 1 || e.reserved != 0 || len(e.db.Plans) != 1 || e.db.Spent != .0012 {
					t.Fatal("rejected requests changed spending or holds")
				}
				e.dayAt(now().AddDate(0, 0, 2))
				if nextDay, err := e.PreviewPlan(input); err != nil || nextDay.Estimate != q.Estimate {
					t.Fatal("daily budget did not reset", nextDay, err)
				}
			})
		}
	}
}
