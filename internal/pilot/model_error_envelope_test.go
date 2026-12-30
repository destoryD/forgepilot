package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

// The outer provider result may report failure even when it carries a
// syntactically valid partial answer. Do not interpret that answer as a grant.
func modelErrorFixture(t *testing.T, failedModel string, goal bool) (*agent.Client, *[]string) {
	t.Helper()
	var requests []string
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, req.Model)
		var answer string
		switch req.Model {
		case "planner":
			answer = `{"advice":"test the changed branch"}`
			if goal {
				answer = `{"steps":[{"title":"Design"}]}`
			}
		case "test":
			answer = `{"summary":"Update y","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		case "critic", "specialist", "review", "QA":
			answer = `{"approved":true,"feedback":"OK"}`
		default:
			t.Fatalf("unexpected model %q", req.Model)
		}
		providerError := "null"
		if req.Model == failedModel {
			providerError = `{"type":"server_error","message":"private-provider-failure"}`
		}
		wire := fmt.Sprintf(`{"error":%s,"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, providerError, answer)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}, nil
	})
	return &agent.Client{HTTPClient: &http.Client{Transport: tr}}, &requests
}

func TestModelErrorEnvelopeStopsPublish(t *testing.T) {
	for _, tc := range []struct {
		model string
		calls int
	}{
		{"none", 4}, {"planner", 1}, {"test", 2}, {"critic", 3}, {"specialist", 4},
	} {
		t.Run(tc.model, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"review_model":"critic","agents":{
				"planner":{"enabled":true,"model":"planner","rate_limit_retries":1,"fallback":{"model":"standby"}},
				"main":{"rate_limit_retries":1,"fallback":{"model":"standby"}},
				"reviewer":{"rate_limit_retries":1,"fallback":{"model":"standby"}},
				"specialists":[{"enabled":true,"stage":"review","name":"QA","model":"specialist","rate_limit_retries":1,"fallback":{"model":"standby"}}]}}`)
			client, requests := modelErrorFixture(t, tc.model, false)
			e.models = client
			if !e.step(t.Context()) {
				t.Fatal("not dispatched")
			}
			task := e.db.Tasks[0]
			if tc.model == "none" {
				if task.Status != "pr_open" || len(f.publications) != 1 || len(*requests) != tc.calls {
					t.Fatal("error:null should be accepted")
				}
				return
			}
			if task.Status != "failed" || task.Attempt != 1 || len(f.publications) != 0 || len(e.db.Pending) != 0 || len(*requests) != tc.calls ||
				len(task.Calls) != tc.calls || task.Calls[tc.calls-1].Status != "failed" || task.Calls[tc.calls-1].Fallback {
				t.Errorf("provider error in %s: requests=%v status=%s publications=%d billed=$%.6f", tc.model, *requests, task.Status, len(f.publications), task.Cost)
			}
			raw := callSnapshot(t, e)
			if bytes.Contains(raw, []byte("private-provider-failure")) {
				t.Error("upstream error leaked into state")
			}
			x, xf := bootCallSnapshot(t, e, raw)
			if x.step(t.Context()) || len(xf.requested) != 0 || len(xf.publications) != 0 || len(x.db.Inflight) != 0 || x.db.Spent != task.Cost {
				t.Fatal("replayed paid attempt or lost settlement")
			}
			checkCallSpend(t, float64(tc.calls*110)/1e6, task.Cost, e.db.Spent)
		})
	}
}

func TestModelErrorEnvelopeStopsReviewRetry(t *testing.T) {
	e, repo, m := failedReview(t)
	enqueueReview(t, e)
	before := e.db.Spent
	client, requests := modelErrorFixture(t, "review", false)
	e.models = client
	if !e.step(t.Context()) {
		t.Fatal("re-review was not dispatched")
	}
	task := e.db.Tasks[0]
	if task.Status != "failed" || task.Attempt != 2 || task.ReviewSource != 0 || task.ApprovalID != "" ||
		len(e.db.Pending) != 0 || len(repo.publications) != 0 || m.tests != 2 || len(*requests) != 1 || (*requests)[0] != "review" {
		t.Fatalf("re-review requests=%v status=%s attempts=%d pending=%d", *requests, task.Status, task.Attempt, len(e.db.Pending))
	}
	last := task.Calls[len(task.Calls)-1]
	if last.Status != "failed" || last.Fallback || last.Model != "review" || last.Estimated {
		t.Fatal("invalid re-review accounting", last)
	}
	checkCallSpend(t, before+.00011, e.db.Spent, task.Cost)
	snapshot := callSnapshot(t, e)
	x, xf := bootCallSnapshot(t, e, snapshot)
	if bytes.Contains(snapshot, []byte("private-provider-failure")) || x.step(t.Context()) ||
		len(xf.requested) != 0 || len(xf.publications) != 0 || x.db.Spent != e.db.Spent {
		t.Fatal("re-review replayed or retained private response")
	}
}

func TestModelErrorEnvelopeStopsPaidGoalPlan(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	client, requests := modelErrorFixture(t, "planner", true)
	e.models = client
	req := planningRequest(t, e)
	result, err := e.DecomposeGoal(t.Context(), req)
	if err == nil || len(result.Steps) != 0 || len(e.db.Plans) != 1 || e.db.Plans[0].Call.Status != "failed" {
		t.Errorf("accepted paid goal with provider error: steps=%d err=%v ledger=%+v", len(result.Steps), err, e.PlanHistory())
	}
	if _, err = e.LookupPlan(req.PlanInput); err == nil {
		t.Error("provider failure cached as successful draft")
	}
	if _, err = e.DecomposeGoal(t.Context(), req); err == nil || len(*requests) != 1 {
		t.Errorf("repeat result err=%v calls=%d", err, len(*requests))
	}
	checkCallSpend(t, .00012, e.db.Spent, e.db.RoleSpend["planner"])
}
