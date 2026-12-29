package pilot

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func mustModelPool(t *testing.T, first string, extras ...string) *agent.KeyPool {
	t.Helper()
	pool, err := agent.NewKeyPool(first, extras)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestModelPoolsAccountingAndFallback(t *testing.T) {
	const first = "private-main"
	const second = "private-secondary"
	const third = "private-third"
	const fallback = "private-fallback"
	const fallback2 = "private-fallback-extra"
	type request struct {
		key    string
		status int
	}
	for _, tc := range []struct {
		name     string
		sequence []request
		records  int
		spent    float64
	}{
		{"rotate", []request{{first, 401}, {second, 429}, {third, 200}, {third, 200}}, 2, 0.000165},
		{"limit", []request{{first, 429}, {second, 429}, {third, 429}, {fallback, 401}, {fallback2, 200}, {first, 200}}, 3, 0.000405},
		{"denied", []request{{first, 401}, {second, 403}, {third, 403}}, 1, 0},
		{"server", []request{{first, 503}, {fallback, 200}, {first, 200}}, 3, 0.000405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			e.cfg.Providers = []Provider{{ID: "other", Endpoint: "https://other.invalid/v1", Protocol: "anthropic"}}
			e.SetProviderKeys(map[string]string{"other": fallback})
			e.SetProviderPools(map[string]*agent.KeyPool{
				"default": mustModelPool(t, first, second, third),
				"other":   mustModelPool(t, fallback, fallback2),
			})
			applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"backup","provider":"other","input_per_million_usd":3,"output_per_million_usd":5}}}}`)
			estimate := e.cfg.reservation()
			e.cfg.ModelKeyEnvs = map[string][]string{"default": {"FORGEPILOT_MODEL_KEY_2", "FORGEPILOT_MODEL_KEY_3"}, "other": {"FORGEPILOT_PROVIDER_OTHER_KEY_2"}}
			if err := e.cfg.Validate(); err != nil || estimate != e.cfg.reservation() {
				t.Fatal("credential count changed reserve", err)
			}
			n := 0
			tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "POST" || n >= len(tc.sequence) {
					t.Fatal("unexpected model request")
				}
				req := tc.sequence[n]
				n++
				extra := req.key == fallback || req.key == fallback2
				if extra {
					if r.URL.String() != "https://other.invalid/v1/messages" || r.Header.Get("x-api-key") != req.key || r.Header.Get("Authorization") != "" {
						t.Fatal("wrong secondary credentials")
					}
				} else if r.URL.String() != "https://example.invalid/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+req.key || r.Header.Get("x-api-key") != "" {
					t.Fatal("wrong primary credentials")
				}
				raw := req.key
				if req.status == 200 {
					content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
					switch {
					case extra:
						raw = fmt.Sprintf(`{"content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":10}}`, content)
					case n == len(tc.sequence):
						raw = fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":50,"completion_tokens":5}}`, `{"approved":true,"feedback":"ok"}`)
					default:
						raw = fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, content)
					}
				}
				return &http.Response{StatusCode: req.status, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			e.models = &agent.Client{APIKey: first, HTTPClient: &http.Client{Transport: tr}}
			if !e.step(t.Context()) {
				t.Fatal("no dispatch")
			}
			job := e.db.Tasks[0]
			if n != len(tc.sequence) || len(job.Calls) != tc.records || math.Abs(job.Cost-tc.spent) > 1e-10 || math.Abs(e.db.Spent-tc.spent) > 1e-10 || e.reserved > 1e-10 {
				t.Fatalf("calls=%d records=%d cost=%v spent=%v outstanding=%v", n, len(job.Calls), job.Cost, e.db.Spent, e.reserved)
			}
			if tc.records == 3 && (!job.Calls[1].Fallback || job.Calls[0].Cost != 0) || tc.records == 2 && job.Calls[0].Fallback {
				t.Fatal("incorrect higher-level fallback")
			}
			if (tc.spent > 0) != (len(f.publications) == 1) {
				t.Fatal("unexpected publication")
			}
			public, _ := e.View()
			if strings.Contains(string(public), "private-") {
				t.Fatal("key leaked to task, event or trace")
			}
		})
	}
}

func TestModelPoolDiagnosticAndDeploymentBoundary(t *testing.T) {
	const primary = "private-primary"
	const standby = "private-standby"
	e, _ := liveHarness(t)
	if err := e.UpdateSettings(policyPatch(t, e, `{"model_key_envs":{"default":["FORGEPILOT_MODEL_KEY_2"]}}`)); err == nil {
		t.Fatal("online policy changed deployment")
	}
	e.cfg.ModelKeyEnvs = map[string][]string{"default": {"FORGEPILOT_TOKEN"}}
	if err := e.cfg.Validate(); err == nil {
		t.Fatal("deployment validator ignored model_key_envs")
	}
	e.cfg.ModelKeyEnvs["default"] = []string{"FORGEPILOT_MODEL_KEY_2"}
	n := 0
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Method != "GET" || r.URL.String() != "https://example.invalid/v1/models" {
			t.Fatal("diagnostics sent a prompt or wrong path")
		}
		code, raw := 401, primary
		if r.Header.Get("Authorization") == "Bearer "+standby {
			code, raw = 200, `{"data":[{"id":"test"},{"id":"private-primary"},{"id":"private-standby"}]}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	e.models = &agent.Client{APIKey: primary, HTTPClient: &http.Client{Transport: tr}}
	if _, err := e.ModelCatalog(t.Context(), ""); err == nil || n != 0 {
		t.Fatal("misconfigured pool failed open")
	}
	e.cfg.Providers = []Provider{{ID: "idle", Endpoint: "https://idle.invalid/v1"}}
	e.cfg.ModelKeyEnvs["idle"] = []string{"FORGEPILOT_PROVIDER_IDLE_KEY_2"}
	e.SetProviderKeys(map[string]string{"idle": "private-idle"})
	e.SetProviderPools(map[string]*agent.KeyPool{
		"default": mustModelPool(t, primary, standby),
		"idle":    mustModelPool(t, "private-idle", "private-idle-secondary"),
	})
	checks, err := e.Diagnose(t.Context())
	if err != nil || n != 2 {
		t.Fatal("unexpected diagnostic request count", n, err)
	}
	found, idle := false, false
	for _, c := range checks {
		if c.Name == "模型服务 · 密钥" && c.Status == "warn" && strings.Contains(c.Message, "首选 #2") && strings.Contains(c.Message, "鉴权拒绝 1 次") {
			found = true
		}
		if c.Name == "模型服务 · idle · 密钥" && strings.Contains(c.Message, "本次未请求目录") {
			idle = true
		}
	}
	if !found || !idle {
		t.Fatal("missing actionable ordinal-only diagnostic")
	}
	ids, err := e.ModelCatalog(t.Context(), "")
	if err != nil || n != 3 || len(ids) != 1 || ids[0] != "test" {
		t.Fatal("catalog contains reflected credentials or unused preferred key")
	}
	b, err := json.Marshal([]any{e.Settings(true), checks, e.db})
	if err != nil || strings.Contains(string(b), "private-") {
		t.Fatal("key leaked to diagnostics, settings or persisted state")
	}
}
