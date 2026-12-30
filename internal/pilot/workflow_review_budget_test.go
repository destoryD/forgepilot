package pilot

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestWorkflowReviewBudget(t *testing.T) {
	e, _ := liveHarness(t)
	const draft = `{
   "daily_usd":0.5,
   "agents":{"main":{"model":"code"},"reviewer":{"model":"review"}},
   "model_routes":[
     {"repo":"demo/checkout","complexity":"simple","max_attempt_usd":0.72,
       "reviewer":{"model":"simple-review","input_per_million_usd":10,"output_per_million_usd":10}},
     {"repo":"demo/checkout","complexity":"complex","max_attempt_usd":3.52,
       "reviewer":{"model":"complex-review","input_per_million_usd":50,"output_per_million_usd":50}}
   ]}`
	// A manual quote can exist even though new outages no longer pause.
	req := workflowInput(t, e, "", draft)
	req.Complexity = "simple"
	original := e.revision()
	p, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	if original != e.revision() || len(e.cfg.ModelRoutes) != 0 {
		t.Fatal("preview mutated settings")
	}
	for _, full := range []workflowAttempt{p.First, p.Repair} {
		if full.Route != 0 || full.Blocked || full.BlockedReason != "" || math.Abs(full.Reserved-.129728) > 1e-12 {
			t.Fatalf("full run: %+v", full)
		}
	}
	check := func(a *workflowAttempt, index int, price float64, model, reason string) {
		t.Helper()
		if a == nil || a.Route != index || a.Blocked || a.Reserved != a.AttemptUSD ||
			math.Abs(a.Reserved-price) > 1e-12 || len(a.Waves) != 1 || a.Waves[0].Stage != "review" ||
			len(a.Waves[0].Roles) != 1 || a.Waves[0].Roles[0].Model != model ||
			a.Waves[0].Roles[0].Reserved != a.Reserved || (reason == "") != (a.BlockedReason == "") ||
			!strings.Contains(a.BlockedReason, reason) {
			t.Fatalf("review %d: %+v", index, a)
		}
	}
	check(p.ReviewFirst, 1, .69728, "simple-review", "全局")
	check(p.ReviewRepair, 2, 3.4864, "complex-review", "全局")
	applyPolicy(t, e, draft)
	var view dashboardView
	raw, err := e.View()
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &view); err != nil || math.Abs(view.AttemptUSD-3.4864) > 1e-12 {
		t.Fatal("highest visible quote", view.AttemptUSD, err)
	}
	prices := e.cfg.routeEstimates()
	if math.Abs(prices.displayMaximum([]Repo{{Name: "other/repo"}})-.129728) > 1e-12 ||
		prices.displayMaximum(nil) != 0 {
		t.Fatal("out of scope quote included")
	}
	e.cfg.Repos[0].DailyUSD = 3
	req = workflowInput(t, e, "", `{"daily_usd":5}`)
	req.Complexity = "simple"
	p, err = e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	check(p.ReviewFirst, 1, .69728, "simple-review", "")
	check(p.ReviewRepair, 2, 3.4864, "complex-review", "仓库")
}

func TestWorkflowReviewBudgetDemo(t *testing.T) {
	e := offline(t)
	req := workflowInput(t, e, "", `{}`)
	req.Repo = e.cfg.Repos[0].Name
	p, err := e.PreviewWorkflow(req)
	if err != nil || p.ReviewFirst != nil || p.ReviewRepair != nil {
		t.Fatal("demo offered review", err)
	}
	raw, err := json.Marshal(p)
	if err != nil || strings.Contains(string(raw), `"review_first"`) || strings.Contains(string(raw), `"review_repair"`) {
		t.Fatal("demo review fields should be omitted", err)
	}
}
