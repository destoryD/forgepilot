package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestAgentRateLimitReviewDoesNotReplayPlanningOrCoding(t *testing.T) {
	for _, mode := range []string{"recover", "fallback", "exhausted", "too-late", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			const config = `{"agents":{"planner":{"enabled":true,"model":"plan"},"main":{"model":"write"},
				"reviewer":{"model":"review","timeout_seconds":20,"fallback":{"model":"standby"}%s}}}`
			applyPolicy(t, e, fmt.Sprintf(config, ""))
			normal := e.cfg.reservation()
			if mode != "disabled" {
				applyPolicy(t, e, fmt.Sprintf(config, `,"rate_limit_retries":1,"retry_delay_seconds":1`))
			}
			if e.cfg.reservation() != normal {
				t.Fatal("increased cost reservation")
			}
			var calls []string
			reviews := 0
			var first, second []byte
			e.models = &agent.Client{APIKey: "test-only", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				var req struct{ Model string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				calls = append(calls, req.Model)
				code, content := 200, ""
				h := make(http.Header)
				switch req.Model {
				case "plan":
					content = `{"advice":"test before approval"}`
				case "write":
					content = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				case "review":
					reviews++
					if reviews == 1 {
						first = callSnapshot(t, e)
						if mode == "too-late" {
							h.Set("Retry-After", "90")
						}
						code = 429
					} else {
						second = callSnapshot(t, e)
						if mode == "recover" {
							content = `{"approved":true,"feedback":"OK"}`
						} else {
							code = 429
						}
					}
				case "standby":
					if mode == "exhausted" {
						code = 429
					} else {
						content = `{"approved":true,"feedback":"OK"}`
					}
				default:
					return nil, fmt.Errorf("unexpected model")
				}
				raw := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, content)
				if code == 429 {
					raw = "private response data"
				}
				return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})}}
			if !e.step(t.Context()) {
				t.Fatal("dispatch")
			}
			task := e.db.Tasks[0]
			expected := []string{"plan", "write", "review"}
			retries := agent.RetryCount(0)
			if mode != "too-late" && mode != "disabled" {
				expected = append(expected, "review")
				retries = 1
				if len(first) == 0 || !bytes.Equal(first, second) {
					t.Fatal("retry altered durable intent")
				}
				old := readCallState(t, second)
				if len(old.Inflight) != 1 || old.Inflight[0].Stage != "review" || len(old.Tasks[0].Calls) != 2 {
					t.Fatal("missing single review registration")
				}
				x, rec := bootCallSnapshot(t, e, second)
				want := .0002 + old.Inflight[0].Estimate
				checkCallSpend(t, want, x.db.Spent, x.db.Tasks[0].Cost)
				if len(x.db.Inflight) != 0 || x.db.Tasks[0].Status != "failed" || x.step(t.Context()) || len(rec.requested) != 0 || len(rec.publications) != 0 {
					t.Fatal("restart automatically replayed work")
				}
			}
			records := 3
			if mode != "recover" {
				expected = append(expected, "standby")
				records++
			}
			if !slices.Equal(calls, expected) || task.Attempt != 1 || len(task.Calls) != records || task.Calls[2].RateLimitRetries != retries || task.Calls[2].Usage.RateLimitRetries != 0 || len(e.db.Inflight) != 0 || len(e.db.History[task.ID]) != 1 {
				t.Fatalf("unexpected execution %s %v calls=%+v", task.Error, calls, task.Calls)
			}
			if records == 4 && (task.Calls[2].Cost != 0 || task.Calls[2].Status != "failed" || !task.Calls[3].Fallback || task.Calls[3].RateLimitRetries != 0) {
				t.Fatal("unexpected fallback accounting")
			}
			want := .0003
			if mode == "exhausted" {
				want = .0002
				if len(f.publications) != 0 || task.Status != "queued" {
					t.Fatal("accepted failed review", task.Status)
				}
			} else if task.Status != "pr_open" || len(f.publications) != 1 {
				t.Fatal("review not enforced", task.Status)
			}
			checkCallSpend(t, want, e.db.Spent, task.Cost, e.db.History[task.ID][0].Cost, e.db.RepoSpend[task.Repo])
			checkCallSpend(t, 0, e.reserved)
			stored := callSnapshot(t, e)
			if bytes.Contains(stored, []byte("private response data")) {
				t.Fatal("stored response body")
			}
			x, _ := bootCallSnapshot(t, e, stored)
			if x.Metrics().RateLimitRetries != int(retries) || x.ProviderOverview().Providers[0].Usage.RateLimitRetries != int(retries) {
				t.Fatal("inaccurate retained retry metrics")
			}
			if x.db.Tasks[0].Calls[2].RateLimitRetries != retries {
				t.Fatal("lost retry count")
			}
			logs := readLogs(t, x, AdminEntry(), LogQuery{Kind: "call", Q: "限流重试"})
			if len(logs.Events) != int(retries) || retries > 0 && (logs.Events[0].RateLimitRetries != 1 || logs.Events[0].Model != "review") {
				t.Fatal("searchable retry log", logs)
			}
		})
	}
}

func TestAgentRateLimitPreviewAndRollback(t *testing.T) {
	e, _ := liveHarness(t)
	const draft = `{"agents":{"main":{"timeout_seconds":25,"rate_limit_retries":2,"fallback":{"model":"backup"}},"repair":{"enabled":true,"rate_limit_retries":1,"retry_delay_seconds":11},
		"specialists":[{"enabled":true,"name":"QA","stage":"review","rate_limit_retries":2,"retry_delay_seconds":7}]}}`
	before := e.revision()
	preview, err := e.PreviewWorkflow(workflowInput(t, e, "", draft))
	if err != nil || before != e.revision() {
		t.Fatal("unexpected save", err)
	}
	main := preview.First.Waves[0].Roles[0]
	fb := main.Fallback
	repair := preview.Repair.Waves[0].Roles[0]
	if main.RateLimitRetries != 2 || main.RetryDelaySeconds != 2 || main.Timeout != 25 || fb == nil || fb.Timeout != 25 || fb.RateLimitRetries != 0 || fb.RetryDelaySeconds != 0 ||
		repair.Name != "返修" || repair.RateLimitRetries != 1 || repair.RetryDelaySeconds != 11 || repair.Timeout != 180 {
		t.Fatal(main, repair, fb)
	}
	applyPolicy(t, e, draft)
	rev := e.revision()
	frozen := e.cfg
	applyPolicy(t, e, `{"agents":{}}`)
	if frozen.team().Main.RateLimitRetries != 2 || e.cfg.team().Main.RateLimitRetries != 0 {
		t.Fatal("dispatch profile not isolated")
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if err := x.UpdateSettings(SettingsPatch{Revision: x.Settings(true).Revision, Rollback: rev}); err != nil {
		t.Fatal(err)
	}
	team := x.cfg.team()
	if team.Main.RateLimitRetries != 2 || team.Repair.RetryDelaySeconds != 11 || team.Specialists[0].RetryDelaySeconds != 7 {
		t.Fatal("rollback lost policy")
	}
	for _, bad := range []string{`{"main":{"rate_limit_retries":null}}`, `{"repair":{"retry_delay_seconds":30}}`, `{"reviewer":{"rate_limit_retries":3}}`, `{"planner":{"rate_limit_retries":1,"retry_delay_seconds":61}}`, `{"specialists":[{"stage":"plan","name":"qa","rate_limit_retries":-1}]}`} {
		values := `{"agents":` + bad + "}"
		if x.UpdateSettings(policyPatch(t, x, values)) == nil {
			t.Fatal("invalid settings", bad)
		}
		if _, err = x.PreviewWorkflow(workflowInput(t, x, "", values)); err == nil {
			t.Fatal("invalid preview", bad)
		}
		for _, historic := range []bool{false, true} {
			db := readCallState(t, callSnapshot(t, x))
			f := db.Settings.Values
			if historic {
				f = db.Settings.History[0].Values
			}
			if f == nil {
				t.Fatal("missing override record")
			}
			f["agents"] = json.RawMessage(bad)
			if CheckState("live", bytes.NewReader(encodeCallState(t, db))) == nil {
				t.Fatal("accepted corrupt role history", bad)
			}
		}
	}
}

func TestAgentRateLimitRecheckBeforePaidRequest(t *testing.T) {
	for _, mode := range []string{"merged", "budget", "manual", "unexplained", "updated-config"} {
		t.Run(mode, func(t *testing.T) {
			e, f, job := queuedCorrection(t)
			applyPolicy(t, e, `{"agents":{"main":{"model":"primary","rate_limit_retries":1,"retry_delay_seconds":1,"fallback":{"model":"backup"}},"reviewer":{"model":"critic"}}}`)
			spent := job.Cost
			pre := len(job.Calls)
			var models []string
			e.models = &agent.Client{APIKey: "fixture", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				var req struct{ Model string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				models = append(models, req.Model)
				if len(models) == 1 {
					switch mode {
					case "merged":
						f.status = taskSignal(job, "merged", "")
					case "budget":
						e.mu.Lock()
						e.db.Spent = e.cfg.Budget
						e.mu.Unlock()
					case "manual":
						applyPolicy(t, e, `{"workflow":{"manual_ci":true}}`)
					case "unexplained":
						applyPolicy(t, e, manualCIRepo)
						f.status.CIUnexplained = true
					case "updated-config":
						applyPolicy(t, e, `{"agents":{"main":{"model":"replacement"}}}`)
					}
					return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
				}
				content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if req.Model == "critic" {
					content = `{"approved":true,"feedback":"accepted"}`
				}
				raw := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":20,"completion_tokens":4}}`, content)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})}}
			if !e.step(t.Context()) || len(e.db.Inflight) != 0 || len(e.allowance.seats) != 0 {
				t.Fatal("invalid settlement")
			}
			if mode == "updated-config" {
				if !slices.Equal(models, []string{"primary", "primary", "critic"}) || job.Calls[pre].RateLimitRetries != 1 || len(f.publications) != 2 || job.Status != "pr_open" {
					t.Fatal("hot edit affected prior dispatch", models, job.Error)
				}
				if e.cfg.team().Main.RateLimitRetries != 0 {
					t.Fatal("edit not applied")
				}
			} else if !slices.Equal(models, []string{"primary"}) || len(f.publications) != 1 || job.Cost != spent || len(job.Calls) != pre+1 || job.Calls[pre].RateLimitRetries != 0 {
				t.Fatal("retried or used fallback after precondition changed", models)
			}
			if mode == "manual" && job.Status != "failed" {
				t.Fatal("manual rule ignored")
			}
			if mode == "unexplained" && (job.Status != "failed" || !strings.Contains(job.Error, unexplainedCIReason)) {
				t.Fatal("missing CI diagnosis changed during backoff", job.Status, job.Error)
			}
			callSnapshot(t, e)
		})
	}
}

func TestAgentRateLimitStoredCallShape(t *testing.T) {
	e, _ := liveHarness(t)
	if !e.step(t.Context()) {
		t.Fatal("dispatch")
	}
	c := &e.db.Tasks[0].Calls[1]
	c.RateLimitRetries = 2
	if err := CheckState("live", bytes.NewReader(encodeCallState(t, e.db))); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*CallRecord){
		func(c *CallRecord) { c.RateLimitRetries = 3 }, func(c *CallRecord) { c.Fallback = true },
		func(c *CallRecord) { c.Stage = "goal" }, func(c *CallRecord) { c.Status = "simulated" },
	} {
		copy := *c
		mutate(c)
		if CheckState("live", bytes.NewReader(encodeCallState(t, e.db))) == nil {
			t.Fatal("accepted invalid call count")
		}
		*c = copy
	}
}
