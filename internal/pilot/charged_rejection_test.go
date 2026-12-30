package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"forgepilot/internal/agent"
)

// A gateway can reject a generation after the provider has metered it.
// Make every later request succeed so an unintended resend can reach publish.
func chargedRejectionClient(t *testing.T, status int) (*agent.Client, *atomic.Int32) {
	t.Helper()
	requests := new(atomic.Int32)
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return nil, err
		}
		code := status
		body := `{"error":{"message":"private-provider-failure"},"usage":{"prompt_tokens":100,"completion_tokens":10}}`
		if requests.Add(1) > 1 {
			code = http.StatusOK
			content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
			if req.Model == "critic" {
				content = `{"approved":true,"feedback":"ok"}`
			}
			body = fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":20,"completion_tokens":5}}`, content)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return &agent.Client{APIKey: "fixture-primary", HTTPClient: &http.Client{Transport: tr}}, requests
}

func TestChargedRejectionStopsGeneration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		rotate bool
	}{
		{"rotation", 429, true}, {"backoff", 429, false}, {"fallback", 503, true},
		{"unauthorized", 401, true}, {"forbidden", 403, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"review_model":"critic","agents":{"main":{"rate_limit_retries":1,
				"retry_delay_seconds":1,"fallback":{"model":"standby"}}}}`)
			client, requests := chargedRejectionClient(t, tc.status)
			e.models = client
			if tc.rotate {
				e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, client.APIKey, "fixture-spare")})
			}
			if !e.step(t.Context()) {
				t.Fatal("not dispatched")
			}
			job := e.db.Tasks[0]
			if requests.Load() != 1 || len(f.publications) != 0 || job.Status != "failed" || !job.interruptedCall() {
				t.Fatalf("requests=%d publications=%d status=%s charged=$%.6f", requests.Load(), len(f.publications), job.Status, job.Cost)
			}
			if tc.rotate && e.providerPools["default"].Health().Switches != 0 {
				t.Fatal("rotated after a metered request")
			}
			raw := callSnapshot(t, e)
			if bytes.Contains(raw, []byte("private-provider-failure")) {
				t.Fatal("provider diagnostics persisted")
			}
			x, xf := bootCallSnapshot(t, e, raw)
			if x.step(t.Context()) || len(xf.requested) != 0 || len(xf.publications) != 0 {
				t.Fatal("restart replayed the paid request")
			}
			for _, engine := range []*Engine{e, x} {
				task := engine.find(job.ID)
				if task.Status != "failed" || task.Attempt != 1 || len(task.Calls) != 1 || len(engine.db.Inflight) != 0 ||
					len(engine.db.Pending) != 0 || engine.reserved != 0 || !strings.Contains(task.Error, "手动重试") {
					t.Fatal("expected a settled task requiring manual review")
				}
				rec := task.Calls[0]
				a := attemptList(t, engine, job.ID, 1)[0]
				if rec.Status != "failed" || rec.Model != "test" || rec.Fallback || rec.Estimated || rec.RateLimitRetries != 0 ||
					rec.Usage != (agent.Usage{Input: 100, Output: 10}) || a.Status != "interrupted" || a.Estimated || a.Calls != 1 {
					t.Fatal("lost metering", rec, a)
				}
				checkCallSpend(t, .00011, task.Cost, rec.Cost, a.Cost, engine.db.Spent,
					engine.db.RepoSpend[task.Repo], engine.db.RoleSpend["main"])
			}
		})
	}
}

func TestChargedRejectionPaidGoal(t *testing.T) {
	e := openPlanning(t, t.TempDir(), &planFixture{recorder: &recorder{}})
	client, requests := chargedRejectionClient(t, http.StatusServiceUnavailable)
	e.models = client
	req := planningRequest(t, e)
	if result, err := e.DecomposeGoal(t.Context(), req); err == nil || len(result.Steps) != 0 {
		t.Fatal("accepted rejected plan")
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models = client
	if _, err := x.DecomposeGoal(t.Context(), req); err == nil || requests.Load() != 1 {
		t.Fatal("replayed rejected plan")
	}
	for _, engine := range []*Engine{e, x} {
		if len(engine.db.Plans) != 1 || len(engine.db.Tasks)+len(engine.db.Goals) != 0 || engine.reserved != 0 {
			t.Fatal("unexpected planning admission or reservation")
		}
		p := engine.db.Plans[0]
		if p.Call.Status != "failed" || p.Estimated || p.Call.Usage != (agent.Usage{Input: 100, Output: 10}) {
			t.Fatal("expected actual usage instead of full planning reserve", p.Call)
		}
		checkCallSpend(t, .00012, p.Call.Cost, engine.db.Spent, engine.db.RepoSpend[req.Repo], engine.db.RoleSpend["planner"])
	}
}
