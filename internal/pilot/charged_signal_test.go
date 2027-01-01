package pilot

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestPartialMeterSettlement(t *testing.T) {
	for _, ordinary := range []string{"", `"input_tokens":-1,`, `"input_tokens":"unknown",`} {
		t.Run(ordinary, func(t *testing.T) {
			checkPartialSettlement(t, ordinary)
		})
	}
}

func checkPartialSettlement(t *testing.T, ordinary string) {
	e, forge := liveHarness(t)
	e.cfg.Protocol, e.defaults.Protocol = "anthropic", "anthropic"
	applyPolicy(t, e, `{"agents":{"main":{"context_kib":16,"max_tokens":700,"cache_write_per_million_usd":100}}}`)
	var calls int
	e.models = &agent.Client{APIKey: "test-primary", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{"usage":{` + ordinary + `"cache_creation_input_tokens":16000,"output_tokens":7}}`))}, nil
	})}}
	if !e.step(t.Context()) || calls != 1 || len(forge.publications) != 0 {
		t.Fatal("expected a single failed request")
	}
	next, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	for _, engine := range []*Engine{e, next} {
		job := engine.db.Tasks[0]
		if !job.interruptedCall() || job.Status != "failed" || len(job.Calls) != 1 || len(engine.db.Inflight) != 0 || engine.reserved != 0 {
			t.Fatal("incomplete settlement", job.Status)
		}
		rec := job.Calls[0]
		// The 16 KiB context plus overhead includes cache writes. Only the remaining
		// 3,040 tokens are charged at the ordinary input rate.
		if !rec.Estimated || rec.Usage != (agent.Usage{Input: 19040, Output: 7, CacheWrite: 16000}) {
			t.Fatal("missing ordinary input must be estimated", rec)
		}
		checkCallSpend(t, 1.6, rec.CacheWriteUSD)
		checkCallSpend(t, 1.603047, rec.Cost, job.Cost, engine.db.Spent, engine.db.RepoSpend[job.Repo], engine.db.RoleSpend["main"])
	}
}

// Aggregate or cache-only counts are evidence of potentially paid work,
// not an input/output split. Any resend in this fixture would succeed.
func TestChargedSignalStopsGeneration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		usage  string
	}{
		{"rotation", 429, `{"total_tokens":140}`},
		{"backoff", 429, `{"total_tokens":140}`},
		{"fallback", 503, `{"total_tokens":140}`},
		{"cache-read", 429, `{"prompt_tokens_details":{"cached_tokens":128}}`},
		{"cache-write", 503, `{"prompt_tokens_details":{"cache_write_tokens":128}}`},
		{"cache-hit", 429, `{"prompt_cache_hit_tokens":128}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, forge := liveHarness(t)
			applyPolicy(t, e, `{"review_model":"critic","agents":{"main":{"rate_limit_retries":1,
				"retry_delay_seconds":1,"cache_write_per_million_usd":4,"fallback":{"model":"standby"}}}}`)
			estimate := e.cfg.route(false).writer.callEstimate()
			client, requests := chargedRejectionClient(t, tc.status)
			next := client.HTTPClient.Transport
			client.HTTPClient.Transport = settingsTransport(func(req *http.Request) (*http.Response, error) {
				resp, err := next.RoundTrip(req)
				if err == nil && resp.StatusCode == tc.status {
					resp.Body.Close()
					resp.Body = io.NopCloser(strings.NewReader(`{"error":"private-signal","usage":` + tc.usage + `}`))
				}
				return resp, err
			})
			e.models = client
			// Without another credential, a 429 would enter the retry delay.
			if tc.name != "backoff" {
				e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, client.APIKey, "fixture-spare")})
			}
			if !e.step(t.Context()) {
				t.Fatal("not dispatched")
			}
			job := e.db.Tasks[0]
			if requests.Load() != 1 || len(forge.publications) != 0 || job.Status != "failed" || !job.interruptedCall() {
				t.Fatalf("HTTP %d: requests=%d publications=%d status=%s charged=$%.6f, want one interrupted call at $%.6f",
					tc.status, requests.Load(), len(forge.publications), job.Status, job.Cost, estimate)
			}
			if pool := e.providerPools["default"]; pool != nil && pool.Health().Switches != 0 {
				t.Fatal("rotated after a potentially paid request")
			}
			raw := callSnapshot(t, e)
			if bytes.Contains(raw, []byte("private-signal")) {
				t.Fatal("upstream diagnostics persisted")
			}
			reopened, after := bootCallSnapshot(t, e, raw)
			for _, engine := range []*Engine{e, reopened} {
				if engine.step(t.Context()) || len(after.requested) != 0 || len(after.publications) != 0 {
					t.Fatal("replayed the uncertain call")
				}
				task := engine.find(job.ID)
				if task.Status != "failed" || task.Attempt != 1 || len(task.Calls) != 1 || len(engine.db.Inflight) != 0 ||
					len(engine.db.Pending) != 0 || engine.reserved != 0 {
					t.Fatal("uncertain generation was not settled once")
				}
				rec, attempt := task.Calls[0], attemptList(t, engine, job.ID, 1)[0]
				if rec.Status != "failed" || rec.Model != "test" || rec.Fallback || !rec.Estimated || rec.RateLimitRetries != 0 ||
					rec.Usage != (agent.Usage{}) || attempt.Status != "interrupted" || !attempt.Estimated || attempt.Calls != 1 {
					t.Fatal("invalid usage or retry", rec, attempt)
				}
				checkCallSpend(t, estimate, rec.Cost, task.Cost, attempt.Cost, engine.db.Spent,
					engine.db.RepoSpend[task.Repo], engine.db.RoleSpend["main"])
			}
		})
	}
}
