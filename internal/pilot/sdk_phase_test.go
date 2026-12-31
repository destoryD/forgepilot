package pilot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A gateway refusal or a billed SDK failure is not a patch verdict. Treating
// its diagnostic as feedback would skip a required first-only reviewer or
// replace genuine instructions on a repair. Keep both paths across restart.
func TestAgentSDKReceiptKeepsReviewPhase(t *testing.T) {
	for _, phase := range []string{"first", "repair"} {
		for _, tc := range []struct {
			name   string
			status int
		}{
			{"missing-alias", 400}, {"unauthorized", 401}, {"forbidden", 403},
			{"too-large", 413}, {"charged-failure", 200}, {"changed-binding", 412},
			{"timeout", 408}, {"rate-limit", 429}, {"unavailable", 503},
		} {
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				old, repo := liveHarness(t)
				cfg := sdkGatewayConfig(old.defaults)
				cfg.Data, cfg.Approval, cfg.Retries = t.TempDir(), false, 2
				cfg.Providers, cfg.Team.Main.Fallback = nil, nil
				for _, when := range []string{"first", "repair"} {
					name := "qa-" + when
					cfg.Team.Specialists = append(cfg.Team.Specialists, Specialist{
						Name: name, Stage: "review", When: when,
						OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{Model: name}},
					})
				}
				qa := "qa-" + phase
				failure := `{"status":"rejected"}`
				cost := .000092 // writer and default reviewer have already completed
				if tc.status == 200 {
					failure = `{"status":"failed","usage":{"input_tokens":7,"output_tokens":0}}`
					cost += .000007
				}
				var calls []string
				recovered := false
				tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" {
						t.Fatal("unexpected gateway request", r.Method, r.URL.Path)
					}
					defer r.Body.Close()
					var body struct{ Model string }
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Fatal("missing SDK job")
					}
					calls = append(calls, body.Model)
					if body.Model == qa && !recovered {
						return catalogResponse(tc.status, failure), nil
					}
					reply := `{"approved":true,"feedback":"ok"}`
					if body.Model == "writer" {
						reply = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
					}
					return catalogResponse(200, fmt.Sprintf(`{"status":"completed","usage":{"input_tokens":20,"output_tokens":8},"output":%q}`, reply)), nil
				})
				client := &agent.Client{APIKey: "synthetic-fixture", HTTPClient: &http.Client{Transport: tr}}
				open := func() *Engine {
					e, err := Open(cfg, repo, client, old.test)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { e.Close() })
					return e
				}
				e := open()
				if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				task := e.db.Tasks[0]
				feedback := ""
				if phase == "repair" {
					feedback = "Keep the previous API compatible."
					task.Feedback = feedback
				}
				want := []string{"writer", "reviewer", qa}
				transient := tc.status == 408 || tc.status == 429 || tc.status == 503
				if transient {
					if !e.step(t.Context()) || task.Status != "queued" || task.Feedback != feedback || !slices.Equal(calls, want) || len(repo.publications) != 0 {
						t.Fatal("temporary rejection changed review phase", task.Status, task.Feedback, calls)
					}
					checkCallSpend(t, cost, task.Cost, e.db.Spent)
					task.Next = time.Time{}
					recovered = true
					if !e.step(t.Context()) || task.Status != "pr_open" || !slices.Equal(calls, append(want, want...)) || len(repo.publications) != 1 {
						t.Fatal("automatic retry must run the same review group", task.Status, task.Error, calls)
					}
					checkCallSpend(t, cost+.000120, task.Cost, e.db.Spent)
					checkCallSpend(t, 0, e.reserved)
					return
				}
				if !e.step(t.Context()) || task.Status != "failed" || task.Error == "" || task.Feedback != feedback ||
					task.Attempt != 1 || task.Max <= 1 || !slices.Equal(calls, want) || len(task.Calls) != 3 ||
					task.Calls[2].Status != "failed" || task.Calls[2].Estimated || bool(task.Calls[2].ReviewRejected) ||
					len(e.db.Inflight) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 || e.step(t.Context()) {
					t.Fatal("expected a terminal stop without patch feedback", task.Status, task.Error, task.Feedback, calls)
				}
				checkCallSpend(t, cost, task.Cost, e.db.Spent)
				checkCallSpend(t, 0, e.reserved)
				callSnapshot(t, e)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}

				recovered = true
				e = open()
				task = e.find(task.ID)
				if task.Status != "failed" || e.step(t.Context()) || !slices.Equal(calls, want) || len(repo.publications) != 0 {
					t.Fatal("restart dispatched without a manual retry", task.Status, calls)
				}
				if err := e.Action(task.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				if task.Feedback != feedback {
					t.Errorf("manual retry changed feedback: got %q, want %q", task.Feedback, feedback)
				}
				if !e.step(t.Context()) || task.Attempt != 2 || task.Status != "pr_open" ||
					!slices.Equal(calls, append(want, want...)) || len(repo.publications) != 1 {
					t.Fatal("retry must run the same review group before publishing", task.Status, task.Error, calls)
				}
				checkCallSpend(t, cost+.000120, task.Cost, e.db.Spent)
				checkCallSpend(t, 0, e.reserved)
				callSnapshot(t, e)
			})
		}
	}
}
