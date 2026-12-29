package pilot

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestFailoverAndNativeReview(t *testing.T) {
	for _, code := range []int{503, 429, 403, 400} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			e, f := liveHarness(t)
			e.cfg.Providers = []Provider{{ID: "backup", Endpoint: "https://backup.invalid/v1", Protocol: "anthropic"}, {ID: "judge", Endpoint: "https://judge.invalid/v1beta", Protocol: "gemini"}}
			e.SetProviderKeys(map[string]string{"backup": "backup-secret", "judge": "judge-secret"})
			initial := e.cfg.reservation()
			applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"fallback-writer","provider":"backup","input_per_million_usd":3,"output_per_million_usd":5}},"reviewer":{"provider":"judge","model":"models/critic"}}}`)
			if e.cfg.reservation() <= initial {
				t.Fatal("fallback not reserved")
			}
			n := 0
			tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
				n++
				key := r.Header.Get("Authorization") + r.Header.Get("x-api-key") + r.Header.Get("x-goog-api-key")
				var raw string
				switch n {
				case 1:
					if r.URL.Host != "example.invalid" || key != "Bearer primary-secret" {
						t.Fatal("wrong default route")
					}
					return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("sensitive error"))}, nil
				case 2:
					if key != "backup-secret" || r.URL.String() != "https://backup.invalid/v1/messages" {
						t.Fatal("incorrect fallback")
					}
					content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
					raw = fmt.Sprintf(`{"content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":10}}`, content)
				case 3:
					if key != "judge-secret" || r.URL.String() != "https://judge.invalid/v1beta/models/critic:generateContent" {
						t.Fatal("incorrect review")
					}
					raw = fmt.Sprintf(`{"candidates":[{"content":{"parts":[{"text":%q}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":5}}`, `{"approved":true,"feedback":"ok"}`)
				default:
					t.Fatal("unexpected extra call")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			e.models = &agent.Client{APIKey: "primary-secret", HTTPClient: &http.Client{Transport: tr}}
			if !e.step(t.Context()) {
				t.Fatal("no dispatch")
			}
			job := e.db.Tasks[0]
			if code == 503 || code == 429 {
				if n != 3 || len(f.publications) != 1 || len(job.Calls) != 3 || !job.Calls[1].Fallback || job.Calls[0].Status != "failed" || math.Abs(job.Cost-0.000405) > 1e-10 {
					t.Fatal(job, n)
				}
			} else if n != 1 || len(f.publications) > 0 {
				t.Fatal("non-transient failure sent code to another provider")
			}
			public, _ := e.View()
			if strings.Contains(string(public), "secret") || strings.Contains(string(public), "sensitive error") {
				t.Fatal("upstream detail leak")
			}
		})
	}
}

func TestRouteValidation(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{ID: "anth", Endpoint: "https://local.invalid", Protocol: "anthropic"}}
	for _, raw := range []string{
		`{"agents":{"main":{"fallback":{"provider":"missing","model":"new"}}}}`,
		`{"agents":{"main":{"fallback":{"model":"test"}}}}`,
		`{"agents":{"main":{"reasoning_effort":"low","fallback":{"provider":"anth","model":"new"}}}}`,
		`{"model_protocol":"gemini"}`,
	} {
		if e.UpdateSettings(policyPatch(t, e, raw)) == nil {
			t.Fatal("invalid override", raw)
		}
	}
	c := e.cfg
	c.Protocol = "gemini"
	c.Model = "../model"
	if c.Validate() == nil {
		t.Fatal("invalid inherited model")
	}
}
