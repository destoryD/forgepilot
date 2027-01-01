package web

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Model and repository access stay entirely in process. Number every draft
// so that a new generation cannot pass as a replay of an older result.
type quoteWindowModel struct {
	webhookClients
	calls int
}

func (*quoteWindowModel) ValidateGoalBrief(b agent.GoalBrief) error {
	return new(agent.Client).ValidateGoalBrief(b)
}

func (m *quoteWindowModel) Decompose(context.Context, agent.GoalBrief) (agent.GoalDraft, error) {
	m.calls++
	return agent.GoalDraft{
		Steps: []agent.GoalStep{{Title: fmt.Sprintf("draft-%d", m.calls)}},
		Usage: agent.Usage{Input: 100, Output: 50},
	}, nil
}

func TestPlanQuoteWindowHTTP(t *testing.T) {
	const window = 64 // Public planning history limit.
	for _, path := range []string{"goals/plan", "v1/goals/plan"} {
		t.Run(path, func(t *testing.T) {
			cfg := pilot.Defaults()
			cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "planner", "https://model.invalid/v1"
			cfg.InputPrice, cfg.OutputPrice = 1, 1
			cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true}}
			cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
			model := &quoteWindowModel{}
			e, err := pilot.Open(cfg, model, model, func(context.Context, string, []string, map[string]string) (string, error) {
				t.Fatal("planning ran a sandbox")
				return "", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			h := Handler(e, fixtureRoot)
			call := func(suffix string, body any, code int, out any) {
				t.Helper()
				raw, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				reply := accountHTTP(t, h, fixtureRoot, path+suffix, string(raw), code)
				if out != nil && json.Unmarshal([]byte(reply), out) != nil {
					t.Fatal("invalid planning response", suffix)
				}
			}
			request := func(n, key int) pilot.PlanRequest {
				return pilot.PlanRequest{
					PlanInput: pilot.PlanInput{Repo: "demo/checkout", GoalBrief: agent.GoalBrief{Title: fmt.Sprintf("goal-%d", n)}},
					Key:       fmt.Sprintf("local-confirmation-%d", key), Confirm: true,
				}
			}
			quote := func(n, key int) pilot.PlanRequest {
				t.Helper()
				req := request(n, key)
				var q pilot.PlanQuote
				call("/preview", req.PlanInput, 200, &q)
				if q.Revision == "" || q.Estimate <= 0 {
					t.Fatal("missing quote")
				}
				req.Revision = q.Revision
				return req
			}
			check := func(suffix string, body any, n int, replayed bool) {
				t.Helper()
				var p pilot.PlanResult
				call(suffix, body, 200, &p)
				if p.Replayed != replayed || p.Cost != .00015 || len(p.Steps) != 1 || p.Steps[0].Title != fmt.Sprintf("draft-%d", n) {
					t.Fatalf("unexpected draft %d (replay=%t): %+v", n, replayed, p)
				}
			}
			first := quote(1, 1)
			check("", first, 1, false)
			second := quote(2, 2)
			check("", second, 2, false)
			// Populate the intervening receipts through the engine to keep
			// the HTTP checks within the normal per-account POST quota.
			for n := 3; n <= window; n++ {
				req := request(n, n)
				q, err := e.PreviewPlan(req.PlanInput)
				if err != nil {
					t.Fatal(err)
				}
				req.Revision = q.Revision
				if p, err := e.DecomposeGoal(t.Context(), req); err != nil || p.Replayed {
					t.Fatal("seed receipt", n, err)
				}
			}
			check("", first, 1, true)
			// Keep the service, policy and account unchanged. The next call
			// removes just the oldest receipt from the lookup window.
			check("", quote(window+1, window+1), window+1, false)
			if model.calls != window+1 || len(e.PlanHistory()) != window {
				t.Fatal("wrong receipt window")
			}
			before := e.PlanHistory()
			_, audit := e.AccessList()
			check("", second, 2, true)
			check("/lookup", second.PlanInput, 2, true)
			call("/lookup", first.PlanInput, 404, nil)
			t.Run("expired-confirmation", func(t *testing.T) {
				raw, err := json.Marshal(first)
				if err != nil {
					t.Fatal(err)
				}
				accountHTTP(t, h, fixtureRoot, path, string(raw), 409)
			})
			_, after := e.AccessList()
			if model.calls != window+1 || !slices.Equal(audit, after) || !slices.Equal(before, e.PlanHistory()) {
				t.Fatalf("expired confirmation caused a new charge or write: got %d model calls, want %d", model.calls, window+1)
			}
			fresh := quote(1, window+2)
			if fresh.Revision == first.Revision {
				t.Fatal("fresh quote reused the expired revision")
			}
			check("", fresh, window+2, false)
			check("", fresh, window+2, true)
			if model.calls != window+2 {
				t.Fatal("fresh confirmation did not generate exactly once")
			}
		})
	}
}
