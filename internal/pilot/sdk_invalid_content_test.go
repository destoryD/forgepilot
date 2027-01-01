package pilot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A completed, metered run with no usable advice, summary or edits cannot tell
// the next attempt how to repair a patch. A genuine edit conflict can.
func TestAgentSDKInvalidContent(t *testing.T) {
	const edits = `"edits":[{"path":"src/y","before":"old","after":"new"}]`
	const feedback = "Keep the previous API compatible."
	for _, tc := range []struct {
		name, model, output, feedback string
	}{
		{"planner-missing", "planner", `{}`, ""},
		{"planner-empty", "planner", `{"advice":""}`, ""},
		{"planner-blank", "planner", `{"advice":"   "}`, feedback},
		{"writer-missing", "writer", `{` + edits + `}`, ""},
		{"writer-empty", "writer", `{"summary":"",` + edits + `}`, ""},
		{"writer-blank", "writer", `{"summary":"   ",` + edits + `}`, feedback},
		{"edits-missing", "writer", `{"summary":"fix"}`, ""},
		{"edits-empty", "writer", `{"summary":"fix","edits":[]}`, feedback},
		{"patch-conflict", "writer", `{"summary":"fix","edits":[{"path":"src/y","before":"missing","after":"new"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, repo := liveHarness(t)
			cfg := sdkGatewayConfig(old.defaults)
			cfg.Data, cfg.Approval, cfg.Retries = t.TempDir(), true, 2
			cfg.Team.Planner = OptionalAgent{Enabled: true, Profile: agent.Profile{
				Model: "planner", Fallback: &agent.Fallback{Provider: "partner", Model: "planner-backup"},
			}}
			var calls []string
			recovered := false
			tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var body struct{ Model string }
				if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Fatal("unexpected SDK request")
				}
				calls = append(calls, body.Model)
				var reply string
				switch body.Model {
				case "planner":
					reply = `{"advice":"Check the visible source."}`
				case "writer":
					reply = `{"summary":"fix",` + edits + `}`
				case "reviewer":
					reply = `{"approved":true,"feedback":"ok"}`
				default:
					t.Fatal("unexpected fallback", body.Model)
				}
				if !recovered && body.Model == tc.model {
					reply = tc.output
				}
				return catalogResponse(200, fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":20,"output_tokens":8}}`, reply)), nil
			})
			client := &agent.Client{APIKey: "synthetic-fixture", HTTPClient: &http.Client{Transport: tr}}
			open := func() *Engine {
				e, err := OpenWithProviderKeys(cfg, repo, client, old.test, map[string]string{"partner": "synthetic-backup"}, nil)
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
			task.Feedback = tc.feedback
			want, cost := []string{"planner"}, .000028
			if tc.model == "writer" {
				want = append(want, "writer")
				cost += .000064
			}
			if !e.step(t.Context()) || task.Attempt != 1 || task.Max <= 1 {
				t.Fatal("expected a first attempt with retries available", task.Status, task.Error)
			}
			checkLedger := func() {
				t.Helper()
				if !slices.Equal(calls, want) || len(task.Calls) != len(want) || len(e.db.Inflight) != 0 ||
					len(e.db.Pending) != 0 || task.ApprovalID != "" || len(repo.publications) != 0 {
					t.Fatal("unexpected dispatch or approval", task.Status, task.Error, calls)
				}
				last := task.Calls[len(want)-1]
				if last.Model != tc.model || last.Status != "failed" || last.Usage != (agent.Usage{Input: 20, Output: 8}) ||
					last.Estimated || last.Fallback || bool(last.ReviewRejected) {
					t.Fatal("invalid SDK charge or verdict", last)
				}
				if len(e.db.History[task.ID]) != 1 {
					t.Fatal("expected exactly one recorded attempt")
				}
				checkCallSpend(t, .000028, task.Calls[0].Cost, e.db.RoleSpend["planner"])
				checkCallSpend(t, cost-.000028, e.db.RoleSpend["main"])
				checkCallSpend(t, cost, task.Cost, e.db.Spent, e.db.RepoSpend[task.Repo], e.db.History[task.ID][0].Cost)
				checkCallSpend(t, 0, e.reserved)
			}
			checkLedger()
			recovered = true
			if tc.name == "patch-conflict" {
				if task.Status != "queued" || !strings.Contains(task.Feedback, "unique visible match") {
					t.Fatal("real edit conflict must allow automatic repair", task.Status, task.Feedback)
				}
				task.Next = time.Time{}
			} else {
				if task.Status != "failed" || task.Error == "" || task.Feedback != tc.feedback || e.step(t.Context()) {
					t.Fatalf("paid invalid result: status=%s feedback=%q error=%q", task.Status, task.Feedback, task.Error)
				}
				callSnapshot(t, e)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e = open()
				task = e.find(task.ID)
				if task.Status != "failed" || task.Error == "" || task.Feedback != tc.feedback || e.step(t.Context()) {
					t.Fatal("restart dispatched a paid run or changed feedback", task.Status, task.Feedback, calls)
				}
				checkLedger()
				if err := e.Action(task.ID, "retry"); err != nil || task.Feedback != tc.feedback {
					t.Fatal("explicit retry must preserve original feedback", err, task.Feedback)
				}
			}
			if !e.step(t.Context()) || task.Attempt != 2 || task.Status != "awaiting_approval" ||
				task.ApprovalID == "" || len(e.db.Pending) != 1 || len(repo.publications) != 0 ||
				!slices.Equal(calls, append(want, "planner", "writer", "reviewer")) {
				t.Fatal("corrected response must still pass review and wait for approval", task.Status, task.Error, calls)
			}
			checkCallSpend(t, cost+.000120, task.Cost, e.db.Spent, e.db.RepoSpend[task.Repo])
			checkCallSpend(t, 0, e.reserved)
			callSnapshot(t, e)
		})
	}
}
