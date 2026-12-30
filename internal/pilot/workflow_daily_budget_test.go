package pilot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func checkWorkflowDaily(t *testing.T, p WorkflowPreview, full, review string) {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, p.BudgetAt)
	if err != nil || at.Location() != time.UTC || at.IsZero() {
		t.Fatalf("missing UTC quote time: %q", p.BudgetAt)
	}
	for i, a := range []*workflowAttempt{&p.First, &p.Repair, p.ReviewFirst, p.ReviewRepair} {
		want := full
		if i >= 2 {
			want = review
		}
		if a == nil || a.BudgetGate != want || a.Blocked || a.BlockedReason != "" || a.Reserved != a.AttemptUSD {
			t.Fatalf("phase %d: want temporary %q, got %+v", i, want, a)
		}
	}
}

func TestWorkflowDailyBudgetHolds(t *testing.T) {
	for _, gate := range []string{"repo_budget", "budget"} {
		t.Run(gate, func(t *testing.T) {
			e, _ := liveHarness(t)
			target := e.cfg.Repos[0]
			if gate == "budget" {
				target.Name = "demo/second"
				e.cfg.Repos = append(e.cfg.Repos, target)
				e.cfg.Budget = .18
			} else {
				e.cfg.Repos[0].DailyUSD = .18
			}
			req := workflowInput(t, e, "", "{}")
			req.Repo, req.Source, req.Complexity = target.Name, "manual", "simple"
			checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, [4]string{}), "", "")
			sub, job, ok := e.claim(t.Context())
			if !ok || job.reservation != queueBaseUSD {
				t.Fatal("first worker did not reserve the Issue")
			}
			defer e.active[job.ID]()
			if err := e.Create(target.Name, "second", ""); err != nil {
				t.Fatal(err)
			}
			// Crossing UTC midnight releases past spend, never an active hold.
			e.db.Day = "2000-01-01"
			p := checkWorkflowSlots(t, e, req, [4]string{})
			checkWorkflowDaily(t, p, gate, gate)
			if p.First.Reserved != queueBaseUSD || p.ReviewFirst.Reserved != .069728 {
				t.Fatal("the hold changed the quote")
			}
			// Let the real scheduler perform its own rollover before the
			// read-only queue check takes a snapshot of the current day.
			e.day()
			checkQueueClaim(t, e, e.db.Tasks[0], gate, "")
			e.work(t.Context(), sub, job)
			checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, [4]string{}), "", "")
			checkQueueClaim(t, e, e.db.Tasks[0], "ready", "")
		})
	}
}

func TestWorkflowDailyBudgetDraft(t *testing.T) {
	e, _ := liveHarness(t)
	e.db.Day, e.db.Spent = now().Format(time.DateOnly), .9
	e.db.RepoSpend = map[string]float64{"demo/checkout": .1, "demo/other": .8}
	e.db.RoleSpend = map[string]float64{"main": .85, "reviewer": .05}
	req := workflowInput(t, e, "", `{"daily_usd":1,"agents":{"reviewer":{"daily_usd":0.1}}}`)
	role := [4]string{"reviewer", "reviewer", "reviewer", "reviewer"}
	checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, role), "budget", "")
	req.Values["daily_usd"] = json.RawMessage("2")
	checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, role), "", "")
	e.db.Day = "2000-01-01"
	checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, [4]string{}), "", "")
	e.db.Day = now().Format(time.DateOnly)
	req.Values["daily_usd"] = json.RawMessage("0.2")
	req.Values["model_routes"] = json.RawMessage(`[{"repo":"demo/checkout","max_attempt_usd":0.01,"main":{"model":"work"}}]`)
	p := checkWorkflowSlots(t, e, req, [4]string{})
	for _, a := range []*workflowAttempt{&p.First, &p.Repair, p.ReviewFirst, p.ReviewRepair} {
		if !a.Blocked || a.BudgetGate != "" {
			t.Fatal("a fixed cap must not be presented as a temporary shortfall")
		}
	}
	demo := offline(t)
	req = workflowInput(t, demo, "", "{}")
	req.Repo = demo.cfg.Repos[0].Name
	b, err := json.Marshal(checkWorkflowSlots(t, demo, req, [4]string{}))
	if err != nil || strings.Contains(string(b), `"budget_at"`) || strings.Contains(string(b), `"budget_day"`) || strings.Contains(string(b), `"budget_gate"`) {
		t.Fatal("demo returned a live budget check")
	}
}

func TestWorkflowDailyBudgetClock(t *testing.T) {
	e, _ := liveHarness(t)
	req := workflowInput(t, e, "", `{"daily_usd":1}`)
	e.db.Day, e.db.Spent = now().AddDate(0, 0, 2).Format(time.DateOnly), 1
	p := checkWorkflowSlots(t, e, req, [4]string{})
	checkWorkflowDaily(t, p, "budget", "budget")
	at, err := time.Parse(time.RFC3339Nano, p.BudgetAt)
	if err != nil || p.BudgetDay != e.db.Day || at.UTC().Format(time.DateOnly) >= p.BudgetDay {
		t.Fatal("server time and projected ledger day must stay distinct", p.BudgetAt, p.BudgetDay)
	}
}

func TestWorkflowDailyBudgetPrecision(t *testing.T) {
	e, _ := exampleRouteEngine(t, exampleRouteCap, false)
	e.cfg.Repos[0].Workers = 1
	_, job, ok := e.claim(t.Context())
	if !ok || job.reservation != exampleRouteCap {
		t.Fatal("missing exact route reservation")
	}
	defer e.active[job.ID]()
	req := workflowInput(t, e, "", `{"daily_usd":0.59264}`)
	req.Source, req.Complexity = "manual", "simple"
	// Worker saturation is independent. A second quoted amount fits
	// exactly even though the individual role prices add up to more.
	p := checkWorkflowSlots(t, e, req, [4]string{})
	checkWorkflowDaily(t, p, "", "")
	if p.First.Reserved != exampleRouteCap || p.First.Route != 1 {
		t.Fatal("lost the accepted route quote")
	}
	req.Values["daily_usd"] = json.RawMessage("0.592639")
	checkWorkflowDaily(t, checkWorkflowSlots(t, e, req, [4]string{}), "repo_budget", "")
}
