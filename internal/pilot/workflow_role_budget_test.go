package pilot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func checkWorkflowSlots(t *testing.T, e *Engine, req WorkflowPreviewRequest, want [4]string) WorkflowPreview {
	t.Helper()
	state, revision, reserved := digest(e.db), e.revision(), e.reserved
	p, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	if state != digest(e.db) || revision != e.revision() || reserved != e.reserved {
		t.Fatal("preview changed the ledger, settings or reservations")
	}
	for i, a := range []*workflowAttempt{&p.First, &p.Repair, p.ReviewFirst, p.ReviewRepair} {
		if a == nil {
			if p.Mode != "demo" || i < 2 {
				t.Fatal("missing preview", i)
			}
			continue
		}
		raw, err := json.Marshal(a)
		if err != nil || a.RoleBudgetSlot != want[i] || strings.Contains(string(raw), `"role_budget_slot"`) != (want[i] != "") {
			t.Fatalf("phase %d: got %q, want %q (%v)", i, a.RoleBudgetSlot, want[i], err)
		}
	}
	return p
}

func TestWorkflowRoleBudgetRoutes(t *testing.T) {
	e, _ := liveHarness(t)
	const draft = `{
		"daily_usd":5, "agents":{"reviewer":{"daily_usd":4}},
		"model_routes":[
			{"repo":"demo/checkout","complexity":"simple","max_attempt_usd":0.72,
			 "reviewer":{"model":"simple-review","input_per_million_usd":10,"output_per_million_usd":10}},
			{"repo":"demo/checkout","complexity":"complex","max_attempt_usd":3.52,
			 "reviewer":{"model":"complex-review","input_per_million_usd":50,"output_per_million_usd":50}}
		]}`
	req := workflowInput(t, e, "", draft)
	req.Complexity = "simple"
	e.db.Day = now().Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = 1, map[string]float64{"reviewer": 1}
	p := checkWorkflowSlots(t, e, req, [4]string{"", "", "", "reviewer"})
	if p.First.Route != 0 || p.Repair.Route != 0 || p.ReviewFirst.Route != 1 || p.ReviewRepair.Route != 2 ||
		p.ReviewRepair.Blocked || p.ReviewRepair.BlockedReason != "" || p.ReviewRepair.Reserved != 3.4864 {
		t.Fatal("daily spend changed the selected route, price or fixed gate")
	}
	e.db.Spent, e.db.RoleSpend["reviewer"] = 3.5, 3.5
	checkWorkflowSlots(t, e, req, [4]string{"", "", "reviewer", "reviewer"})
	// Permanent failures take precedence even when the role is also exhausted.
	req.Values["daily_usd"] = json.RawMessage("0.5")
	p = checkWorkflowSlots(t, e, req, [4]string{})
	if p.ReviewFirst.BlockedReason == "" || p.ReviewRepair.BlockedReason == "" {
		t.Fatal("missing fixed re-review budget warning")
	}
}

func TestWorkflowRoleBudgetUTCHolds(t *testing.T) {
	e, _ := liveHarness(t)
	req := workflowInput(t, e, "", `{"agents":{
		"main":{"daily_usd":1,"fallback":{"model":"backup"}},
		"planner":{"enabled":true,"daily_usd":1},
		"repair":{"enabled":true,"daily_usd":1},
		"reviewer":{"daily_usd":1}}}`)
	e.db.Day = now().Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = 3.9, map[string]float64{"main": .9, "planner": 1, "repair": 1, "reviewer": 1}
	// The writer's primary fits, but adding its fallback makes it the first
	// failing role, ahead of the planner. Re-reviews skip both.
	checkWorkflowSlots(t, e, req, [4]string{"main", "repair", "reviewer", "reviewer"})
	e.db.Day = "2000-01-01"
	checkWorkflowSlots(t, e, req, [4]string{})
	hold := &roleHold{slot: "planner", remaining: 1}
	e.allowance.claims = map[string]map[string]*roleHold{"active": {"规划": hold}}
	e.setReservation("active", hold.remaining)
	checkWorkflowSlots(t, e, req, [4]string{"planner", "planner", "", ""})
	if len(e.allowance.claims) != 1 || e.allowance.claims["active"]["规划"] != hold || hold.remaining != 1 {
		t.Fatal("preview modified the active hold")
	}
	e.releaseRoles("active")
	e.db.Day = now().Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = .88, nil // legacy unattributed spend, exactly enough for main
	checkWorkflowSlots(t, e, req, [4]string{})
	e.db.Spent = .89
	checkWorkflowSlots(t, e, req, [4]string{"main", "", "", ""})
}

func TestWorkflowRoleBudgetDraftSlots(t *testing.T) {
	e, _ := liveHarness(t)
	e.db.Day = now().Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = .95, map[string]float64{"specialist:1": .95}
	const a = `{"name":"已停用","stage":"plan","enabled":false,"daily_usd":1}`
	const b = `{"name":"新复核员","stage":"review","enabled":true,"when":"first","daily_usd":1}`
	req := workflowInput(t, e, "", `{"agents":{"specialists":[`+a+`,`+b+`]}}`)
	checkWorkflowSlots(t, e, req, [4]string{})
	req = workflowInput(t, e, "", `{"agents":{"specialists":[`+b+`,`+a+`]}}`)
	checkWorkflowSlots(t, e, req, [4]string{"specialist:1", "", "specialist:1", ""})

	demo := offline(t)
	demo.db.Day, demo.db.Spent = now().Format(time.DateOnly), 1
	req = workflowInput(t, demo, "", `{"agents":{"main":{"daily_usd":1}}}`)
	req.Repo = demo.cfg.Repos[0].Name
	checkWorkflowSlots(t, demo, req, [4]string{})
}
