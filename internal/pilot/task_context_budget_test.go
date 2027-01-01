package pilot

import (
	"context"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func newContextTask(t *testing.T, e *Engine) *Task {
	t.Helper()
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := e.Create("demo/checkout", "核对订单", strings.Repeat("检", 3900)+"不要漏掉这条要求"); err != nil {
		t.Fatal(err)
	}
	return e.db.Tasks[0]
}

func TestManualContextBudgetBeforeAnyRole(t *testing.T) {
	for _, tc := range []struct{ name, policy, stage string }{
		{"planning", `{"agents":{"planner":{"enabled":true,"context_kib":8}}}`, "规划"},
		{"writer", `{"agents":{"planner":{"enabled":true},"main":{"context_kib":8}}}`, "编码"},
		{"review", `{"agents":{"reviewer":{"context_kib":8}}}`, "审查"},
		{"expert", `{"agents":{"specialists":[{"stage":"review","name":"extra","enabled":true,"when":"first","context_kib":8}]}}`, "审查"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, tc.policy)
			job := newContextTask(t, e)
			plan := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready"))
			want := map[string]string{"规划": "plan", "编码": "code", "审查": "review"}[tc.stage]
			if plan.ContextLimitStage != want || len(job.Calls) != 0 || len(e.db.Inflight) != 0 {
				t.Fatal("static overflow not previewed", plan.ContextLimitStage, want)
			}
			if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, tc.stage+"阶段") ||
				!strings.Contains(job.Error, "上下文") || strings.Contains(job.Error, "不要漏") || job.Cost != 0 || e.db.Spent != 0 ||
				len(job.Calls) != 0 || len(f.requested) != 0 || len(f.publications) != 0 || e.reserved != 0 || len(e.db.Inflight) != 0 {
				t.Fatal("incomplete task crossed a paid boundary", job.Status, job.Error, len(job.Calls))
			}
			x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.step(t.Context()) || len(xf.requested) != 0 {
				t.Fatal("context stop automatically retried")
			}
			if tc.name == "expert" {
				// The task still exceeds the first-only reviewer's limit. A
				// manual retry cannot convert that diagnostic into a repair.
				if err := x.Action(job.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				retried := x.find(job.ID)
				next := readDispatchPlan(t, requireQueueDetail(t, x, retried, "ready"))
				if next.Repair || next.ContextLimitStage != "review" || retried.Feedback != "" {
					t.Fatalf("retry bypassed first-only review: repair=%t limit=%q feedback=%q", next.Repair, next.ContextLimitStage, retried.Feedback)
				}
				if !x.step(t.Context()) || retried.Status != "failed" || len(retried.Calls) != 0 ||
					len(xf.requested) != 0 || len(xf.publications) != 0 || x.db.Spent != 0 {
					t.Fatal("unchanged context limit allowed paid work", retried.Status, retried.Error)
				}
			}
		})
	}
}

func TestManualContextBudgetSkipsInactiveRoles(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true,"agents":{"repair":{"enabled":true,"context_kib":8},"specialists":[{"stage":"review","name":"conditional","enabled":true,"when":"repair","context_kib":8}]}}`)
	job := newContextTask(t, e)
	if p := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready")); p.ContextLimitStage != "" {
		t.Fatal("dormant route gave warning", p.ContextLimitStage)
	}
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(f.requested) != 1 || f.requested[0].Description != job.Description || len(job.Calls) != 2 {
		t.Fatal("dormant route blocked active roles", job.Status, job.Error)
	}
}

type contextModel struct {
	*recorder
	advisors   int
	largePatch bool
}

func (m *contextModel) Plan(context.Context, agent.Task) (agent.Plan, error) {
	m.advisors++
	return agent.Plan{Advice: strings.Repeat("a", 3600), Usage: agent.Usage{Input: 100}}, nil
}

func (m *contextModel) Propose(ctx context.Context, task agent.Task) (agent.Proposal, error) {
	p, err := m.recorder.Propose(ctx, task)
	if m.largePatch {
		p.Changes["src/y"] = strings.Repeat("<", 1400)
	}
	return p, err
}

func TestManualContextGrowthStopsBeforeNextPaidCall(t *testing.T) {
	for _, tc := range []struct{ name, policy, stage string }{
		{"after-advice", `{"agents":{"planner":{"enabled":true},"main":{"context_kib":8},"specialists":[{"name":"second","stage":"plan","enabled":true}]}}`, "编码"},
		{"second-wave", `{"agents":{"planner":{"enabled":true},"specialists":[{"name":"second","stage":"plan","enabled":true,"context_kib":8},{"name":"third","stage":"plan","enabled":true,"parallel":true,"depends_on":["规划"]}]}}`, "规划"},
		{"before-writing", `{"agents":{"planner":{"enabled":true},"reviewer":{"context_kib":8}}}`, "审查"},
		{"escaped-patch", `{"agents":{"specialists":[{"name":"second","stage":"review","enabled":true,"context_kib":8}]}}`, "审查"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, tc.policy)
			m := &contextModel{recorder: f, largePatch: tc.name == "escaped-patch"}
			e.models = m
			if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			if err := e.Create("demo/checkout", "核对订单", strings.Repeat("单", 1600)); err != nil {
				t.Fatal(err)
			}
			job := e.db.Tasks[0]
			if p := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready")); p.ContextLimitStage != "" {
				t.Fatal("warned about future advice or patch", p.ContextLimitStage)
			}
			if m.largePatch {
				e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
			}
			if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, tc.stage+"阶段") ||
				!strings.Contains(job.Error, "上下文") || job.Attempt != 1 || len(job.Calls) != 1 || job.Calls[0].Status != "ok" ||
				job.Cost <= 0 || e.db.Spent != job.Cost || e.reserved != 0 || len(e.db.Inflight) != 0 || len(f.publications) != 0 {
				t.Fatal("expected one settled call and no retry", job.Status, job.Error, len(job.Calls))
			}
			if m.largePatch && (m.advisors != 0 || len(f.requested) != 1) || !m.largePatch && (m.advisors != 1 || len(f.requested) != 0) {
				t.Fatal("started work after context overflow", m.advisors, len(f.requested))
			}
			x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.step(t.Context()) || len(xf.requested) != 0 || x.db.Spent != job.Cost {
				t.Fatal("context failure retried on restart")
			}
		})
	}
}
