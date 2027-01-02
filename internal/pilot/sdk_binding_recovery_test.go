package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestAgentSDKBindingRecovery(t *testing.T) {
	for _, scenario := range []string{"merged-during-catalog", "crash-after-rejection", "charged-failure", "writer-rejection", "writer-charged", "writer-oversized"} {
		t.Run(scenario, func(t *testing.T) {
			old, repo := liveHarness(t)
			cfg := sdkGatewayConfig(old.defaults)
			cfg.Data = t.TempDir()
			cfg.Providers = nil
			cfg.Team.Main.Fallback = nil
			cfg.Model = "writer@" + strings.Repeat("a", 64)
			cfg.Reviewer = "reviewer@" + strings.Repeat("b", 64)
			cfg.Retries = 2
			var calls []string
			var task *Task
			var merge, reject bool
			transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" {
					if merge {
						repo.status = taskSignal(task, "merged", "")
						merge = false
					}
					return catalogResponse(200, fmt.Sprintf(`{"data":[{"id":%q},{"id":%q}]}`, cfg.Model, cfg.Reviewer)), nil
				}
				var job struct{ Model string }
				defer r.Body.Close()
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&job) != nil {
					t.Fatal("unexpected request")
				}
				calls = append(calls, strings.Split(job.Model, "@")[0])
				output := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if reject && ((job.Model == cfg.Model) == strings.HasPrefix(scenario, "writer-")) {
					if scenario == "writer-oversized" {
						// Gateway discarded the oversized answer after metering it.
						return catalogResponse(200, `{"status":"failed","usage":{"input_tokens":43,"output_tokens":10,"cache_read_tokens":2,"cache_write_tokens":3}}`), nil
					}
					if scenario == "charged-failure" || scenario == "writer-charged" {
						return catalogResponse(200, `{"status":"failed","usage":{"input_tokens":9,"output_tokens":0}}`), nil
					}
					return catalogResponse(412, `{"status":"rejected"}`), nil
				}
				if job.Model == cfg.Reviewer {
					output = `{"approved":true,"feedback":"ok"}`
				}
				return catalogResponse(200, fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":20,"output_tokens":8}}`, output)), nil
			})
			client := &agent.Client{APIKey: "synthetic-placeholder", HTTPClient: &http.Client{Transport: transport}}
			open := func() *Engine {
				x, err := Open(cfg, repo, client, old.test)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { x.Close() })
				return x
			}
			e := open()
			if n, err := e.Scan(t.Context(), "issue"); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			task = e.db.Tasks[0]
			switch scenario {
			case "merged-during-catalog":
				if !e.step(t.Context()) || task.Status != "pr_open" {
					t.Fatal(task.Status, task.Error)
				}
				repo.status = taskSignal(task, "failed", "prior feedback")
				if err := e.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "queued" {
					t.Fatal(task.Status, err)
				}
				task.Next = time.Time{}
				merge = true
				before := e.db.Spent
				if !e.step(t.Context()) || merge {
					t.Fatal("catalog not checked")
				}
				if task.Status != "merged" || len(calls) != 2 || e.db.Spent != before || len(repo.publications) != 1 {
					t.Errorf("repaired after PR merged during SDK GET: status=%s calls=%v spent=%f -> %f", task.Status, calls, before, e.db.Spent)
				}
			default:
				reject = true
				sub, job, ok := e.claim(t.Context())
				if !ok {
					t.Fatal("no job")
				}
				wantErr, wantStatus, n := agent.ErrSDKBindingMismatch, "reviewing", 2
				if strings.HasPrefix(scenario, "writer-") {
					wantStatus, n = "running", 1
				}
				if scenario == "charged-failure" || scenario == "writer-charged" || scenario == "writer-oversized" {
					wantErr = agent.ErrSDKRunFailed
				}
				if err := e.execute(sub, job, &result{}); !errors.Is(err, wantErr) {
					t.Fatal(err)
				}
				if task.Status != wantStatus || task.ReviewStop != sdkSettledStop || len(e.db.Inflight) != 0 || len(task.Calls) != n || task.Calls[n-1].Status != "failed" {
					t.Fatal(task.Status)
				}
				before := e.db.Spent
				if err := CheckReviewStop("live", bytes.NewReader(callSnapshot(t, e))); err != nil {
					t.Fatal(err)
				}
				e.active[job.ID]()
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				reject = false
				e = open()
				task = e.find(job.ID)
				restart := task.Status
				if restart != "failed" || task.ReviewStop != reviewService || e.step(t.Context()) || len(calls) != n || e.db.Spent != before || len(repo.publications) != 0 {
					t.Fatalf("repeated request after settled failure: restart=%s status=%s calls=%v spent=%f -> %f", restart, task.Status, calls, before, e.db.Spent)
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e = open()
				task = e.find(job.ID)
				if e.step(t.Context()) || task.Status != "failed" || len(calls) != n || e.db.Spent != before {
					t.Fatal("restart re-executed closed attempt")
				}
				if scenario == "writer-oversized" {
					h := readTokenHistory(t, e, AdminEntry())
					if h.Partial || len(h.Rows) != 1 || h.Rows[0].Calls != 1 || h.Rows[0].Failed != 1 ||
						h.Rows[0].Estimated != 0 || h.Rows[0].Input != 43 || h.Rows[0].Output != 10 ||
						h.Rows[0].Read != 2 || h.Rows[0].Write != 3 || h.Rows[0].Coverage.Reported != 1 {
						t.Fatalf("lost metered failure: %+v", h)
					}
					// 38 ordinary inputs at 2, 2 reads at 1, 3 writes at 4, 10 outputs at 3.
					checkCallSpend(t, .000120, before, task.Cost, task.Calls[0].Cost, h.Rows[0].Cost)
				}
				if err := e.Action(task.ID, "retry"); err != nil || task.Feedback != "" || !e.step(t.Context()) || len(calls) != n+2 || task.Status != "pr_open" {
					t.Fatal("manual retry", err, task.Status, task.Error, calls)
				}
			}
		})
	}
}

func TestAgentSDKSettledStopValidation(t *testing.T) {
	state := State{Mode: "live", Schema: 10}
	for _, tc := range []struct{ status, stage string }{
		{"running", "plan"}, {"running", "code"}, {"reviewing", "review"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			task := Task{ID: "task", Attempt: 2, Status: tc.status, ReviewStop: sdkSettledStop}
			if state.validReviewStop(&task) {
				t.Fatal("accepted a stop with no failed call")
			}
			task.Calls = []CallRecord{{Attempt: 1, Status: "failed", Stage: tc.stage}}
			if state.validReviewStop(&task) {
				t.Fatal("accepted a previous attempt")
			}
			call := &task.Calls[0]
			call.Attempt, call.Status = 2, "completed"
			if state.validReviewStop(&task) {
				t.Fatal("accepted a successful receipt")
			}
			call.Status = "failed"
			wrongStage := "review"
			if tc.status == "reviewing" {
				wrongStage = "code"
			}
			call.Stage = wrongStage
			if state.validReviewStop(&task) {
				t.Fatal("accepted a different stage")
			}
			call.Stage = tc.stage
			task.move(tc.status, "parallel sibling started")
			if task.ReviewStop != sdkSettledStop || !state.validReviewStop(&task) {
				t.Fatal("lost a settled stop")
			}
			for _, status := range []string{"queued", "failed", "cancelled", "approval"} {
				other := task
				other.Status = status
				if state.validReviewStop(&other) {
					t.Fatal("accepted SDK stop in", status)
				}
				other.move(status, "end of wave")
				if other.ReviewStop != "" {
					t.Fatal("stale SDK stop in", status)
				}
			}
		})
	}
	var value reviewStop
	if err := json.Unmarshal([]byte(`"sdk"`), &value); err != nil || value != sdkSettledStop {
		t.Fatal(err, value)
	}
	if err := json.Unmarshal([]byte(`"sdk-unknown"`), &value); err == nil {
		t.Fatal("accepted unknown stop")
	}
}
