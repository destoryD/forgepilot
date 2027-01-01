package pilot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

const exactRoleCap = .115904

func boundaryRolePolicy(role string, attempt, daily, backupRate float64) string {
	model := "writer"
	if role == "reviewer" {
		model = "review"
	}
	return fmt.Sprintf(`{"agents":{%q:{"model":%q,"context_kib":48,"max_tokens":4096,"attempt_usd":%.6f,"daily_usd":%.6f,
		"input_per_million_usd":1,"output_per_million_usd":2,
		"fallback":{"model":"backup","input_per_million_usd":%g,"output_per_million_usd":%g}}}}`,
		role, model, attempt, daily, backupRate, backupRate)
}

type boundaryRoleModels struct {
	*recorder
	extraInput int
}

func (m *boundaryRoleModels) Propose(ctx context.Context, task agent.Task) (agent.Proposal, error) {
	p, err := m.recorder.Propose(ctx, task)
	// The primary settles at $0.06 and the fallback needs $0.055904.
	// Their floating-point sum is one representable step above the cap.
	p.Usage = agent.Usage{Input: 48*1024 + 2656, Output: 4096}
	if len(m.requested) == 1 {
		p.Usage.Input += m.extraInput
		return p, context.DeadlineExceeded
	}
	return p, err
}

func TestRoleCapBoundary(t *testing.T) {
	for _, tc := range []struct {
		name           string
		attempt, daily float64
	}{
		{"attempt", exactRoleCap, 0},
		{"daily", 0, exactRoleCap},
		{"both", exactRoleCap, exactRoleCap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, boundaryRolePolicy("main", tc.attempt, tc.daily, 1))
			e.models = &boundaryRoleModels{recorder: f}
			task := e.db.Tasks[0]
			sub, job, ok := e.claim(t.Context())
			if !ok {
				t.Fatal("an exactly funded primary and fallback were not admitted")
			}
			checkCallSpend(t, exactRoleCap, e.allowance.claims[job.ID]["主 Agent"].remaining)
			e.work(t.Context(), sub, job)
			if task.Status != "pr_open" || len(f.publications) != 1 || len(f.requested) != 2 ||
				len(task.Calls) != 3 || task.Calls[0].Status != "failed" || task.Calls[0].Fallback ||
				task.Calls[1].Status != "ok" || !task.Calls[1].Fallback || task.Calls[1].Model != "backup" ||
				task.Calls[2].Stage != "review" {
				t.Fatal(task.Status, task.Error, task.Calls)
			}
			checkCallSpend(t, .06, task.Calls[0].Cost)
			checkCallSpend(t, .055904, task.Calls[1].Cost)
			checkCallSpend(t, exactRoleCap, e.db.RoleSpend["main"])
			checkCallSpend(t, exactRoleCap+.00005, e.db.Spent, task.Cost)
			if e.reserved != 0 || len(e.allowance.claims)+len(e.allowance.seats)+len(e.db.Inflight) != 0 {
				t.Fatal("settled calls left a reservation, seat or pending charge")
			}
		})
	}
}

func TestRoleCapBoundaryRejectsShortBudget(t *testing.T) {
	for _, caps := range [][2]float64{{.115903, 0}, {0, .115903}} {
		e, _ := liveHarness(t)
		before := e.revision()
		err := e.UpdateSettings(policyPatch(t, e, boundaryRolePolicy("main", caps[0], caps[1], 1)))
		if err == nil || !strings.Contains(err.Error(), "预算") || e.revision() != before {
			t.Fatal("accepted settings one microdollar short", caps, err)
		}
	}
}

func TestRoleCapBoundaryStopsUnfundedFallback(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		attempt, daily, backupRate float64
		extraInput                 int
	}{
		{"attempt", exactRoleCap, 0, 1, 1},
		{"daily", 0, exactRoleCap, 1, 1},
		// Even a positive price that disappears in a floating-point
		// sum cannot authorize another call after the cap is exhausted.
		{"attempt depleted", .06, 0, 1e-18, 0},
		{"daily depleted", 0, .06, 1e-18, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, boundaryRolePolicy("main", tc.attempt, tc.daily, tc.backupRate))
			e.models = &boundaryRoleModels{recorder: f, extraInput: tc.extraInput}
			task := e.db.Tasks[0]
			if !e.step(t.Context()) || len(f.requested) != 1 || len(task.Calls) != 1 || len(f.publications) != 0 ||
				task.Calls[0].Status != "failed" || task.Calls[0].Fallback || e.reserved != 0 {
				t.Fatal("unfunded fallback or incorrect settlement", task.Status, task.Error, task.Calls)
			}
			checkCallSpend(t, .06+float64(tc.extraInput)/1e6, task.Cost, e.db.Spent, e.db.RoleSpend["main"])
			if task.Feedback != "" {
				t.Fatal("a rejected fallback must not turn a first attempt into a repair", task.Feedback)
			}
		})
	}
}

func TestRoleCapBoundaryReviewOnly(t *testing.T) {
	e, repo, models := failedReview(t)
	applyPolicy(t, e, boundaryRolePolicy("reviewer", exactRoleCap, exactRoleCap, 1))
	task := e.db.Tasks[0]
	preview, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: e.revision(), Repo: task.Repo, Source: task.Source})
	if err != nil || preview.ReviewFirst == nil || preview.ReviewFirst.BlockedReason != "" || preview.ReviewFirst.RoleBudgetSlot != "" {
		t.Fatal("review-only workflow blocked", preview.ReviewFirst, err)
	}
	checkCallSpend(t, exactRoleCap, preview.ReviewFirst.Reserved, reviewQuote(t, e).EstimateUSD)
	enqueueReview(t, e)
	models.unavailable = false
	sub, job, ok := e.claim(t.Context())
	if !ok || job.reviewDraft == nil || len(e.allowance.claims[job.ID]) != 1 || e.allowance.claims[job.ID]["审查"] == nil {
		t.Fatal("review-only claim lost patch or reserved unrelated roles")
	}
	checkCallSpend(t, exactRoleCap, e.reserved)
	e.work(t.Context(), sub, job)
	if task.Status != "awaiting_approval" || len(repo.publications) != 0 || len(models.calls) != 5 ||
		models.calls[4] != "review" || e.reserved != 0 {
		t.Fatal("expected a single review followed by manual approval", task.Status, task.Error, models.calls)
	}
}

func TestRoleCapBoundaryGoalPlanning(t *testing.T) {
	e, f := liveHarness(t)
	model := &planFixture{recorder: f}
	e.models = model
	// The planner reserves (10848 * .1 + 1024 * .4) / 1e6, which rounds
	// just above its decimal cap even without a fallback.
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true,"model":"planner","context_kib":8,"max_tokens":1024,
		"input_per_million_usd":0.1,"output_per_million_usd":0.4,"attempt_usd":0.0014944}}}`)
	input := PlanInput{Repo: e.db.Tasks[0].Repo, GoalBrief: agent.GoalBrief{Title: "Check compatibility"}}
	quote, err := e.PreviewPlan(input)
	if err != nil || model.requests.Load() != 0 {
		t.Fatal("unexpected planning preview", quote, err)
	}
	checkCallSpend(t, .0014944, quote.Estimate)
	result, err := e.DecomposeGoal(t.Context(), PlanRequest{PlanInput: input, Revision: quote.Revision, Key: "role-boundary-goal", Confirm: true})
	if err != nil || result.Estimated || model.requests.Load() != 1 || e.reserved != 0 {
		t.Fatal("unexpected planning settlement", result, err)
	}
	checkCallSpend(t, .000052, result.Cost, e.db.Spent, e.db.RoleSpend["planner"])
}
