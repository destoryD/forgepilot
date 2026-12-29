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

func TestCacheRoutePricesAndReserve(t *testing.T) {
	r := role{stage: "code", profile: agent.Profile{
		InputPrice: 10, OutputPrice: 10, CacheReadPrice: 2, CacheWritePrice: 30,
		Fallback: &agent.Fallback{Model: "backup", InputPrice: 20, OutputPrice: 20},
	}}
	u := agent.Usage{Input: 100, Output: 10, CacheRead: 40, CacheWrite: 20}
	total, read, write := r.charges(u)
	if total != 1180e-6 || read != 80e-6 || write != 600e-6 {
		t.Fatal(total, read, write)
	}
	if r.fallback().cost(u) != 2200e-6 {
		t.Fatal("primary cache rates applied to fallback")
	}
	const inputs = 48*1024 + 2656
	const outputs = 8192
	if math.Abs(r.estimate()-(inputs*(30+20)+outputs*(10+20))/1e6) > 1e-12 {
		t.Fatal("failed to reserve highest rate for each route")
	}
	r.profile.Fallback.CacheReadPrice = 32
	r.profile.Fallback.CacheWritePrice = 15
	if r.fallback().cost(u) != 2580e-6 || math.Abs(r.estimate()-(inputs*(30+32)+outputs*(10+20))/1e6) > 1e-12 {
		t.Fatal("fallback rates or estimate")
	}
	u.CacheWrite = 61
	if r.cost(u) != 1100e-6 {
		t.Fatal("invalid breakdown received a discount")
	}
	cfg := Defaults()
	cfg.Providers = []Provider{{ID: "native", Endpoint: "https://gemini.invalid/v1beta", Protocol: "gemini"}}
	r.profile.Fallback.Provider = "native"
	cfg.Team = &AgentTeam{Main: r.profile}
	if cfg.Validate() == nil {
		t.Fatal("unsupported fallback cache write rate")
	}
	r.profile.Fallback.CacheWritePrice = 0
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCacheAccountingHistoryAndDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name              string
		fallback          bool
		count             int
		cost, read, write float64
	}{
		{"standard", false, 2, 1180e-6, 80e-6, 600e-6},
		{"fallback", true, 3, 2200e-6, 800e-6, 400e-6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"main":{"input_per_million_usd":10,"output_per_million_usd":10,"cache_read_per_million_usd":2,"cache_write_per_million_usd":30,"fallback":{"model":"other","input_per_million_usd":20,"output_per_million_usd":20}}}}`)
			calls := 0
			tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "example.invalid" {
					t.Fatal("unexpected host")
				}
				if r.Method == "GET" {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"test"},{"id":"other"}]}`))}, nil
				}
				calls++
				if tc.fallback && calls == 1 {
					return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				usage := `{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":20}}`
				if calls == tc.count {
					content = `{"approved":true,"feedback":"ok"}`
					usage = `{"prompt_tokens":50,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":999}}`
				}
				wire := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":%s}`, content, usage)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}, nil
			})
			e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}}
			if !e.step(t.Context()) || len(f.publications) != 1 || calls != tc.count {
				t.Fatal("unexpected dispatch")
			}
			job := e.db.Tasks[0]
			writer := job.Calls[tc.count-2]
			if writer.Usage.Input != 100 || writer.Usage.CacheWrite != 20 || writer.Usage.CacheRead != 40 || writer.Cost != tc.cost || writer.CacheReadUSD != tc.read || writer.CacheWriteUSD != tc.write {
				t.Fatalf("writer: %+v", writer)
			}
			want := tc.cost + 55e-6
			if math.Abs(job.Cost-want) > 1e-12 || job.Cost != e.db.Spent || e.reserved > 1e-10 || job.Cost != e.db.History[job.ID][0].Cost {
				t.Fatal("double charge or incorrect settlement")
			}
			metrics := e.Metrics()
			if metrics.InputTokens != 150 || metrics.CacheReadTokens != 40 || metrics.CacheWriteTokens != 20 || metrics.OutputTokens != 15 {
				t.Fatal("metrics mismatch")
			}
			checks, err := e.Diagnose(t.Context())
			if err != nil || calls != tc.count {
				t.Fatal("diagnostics sent a prompt", err)
			}
			found := false
			for _, c := range checks {
				if c.Name == "缓存计费" && strings.Contains(c.Message, "读取 40、写入 20") {
					found = true
				}
			}
			if !found {
				t.Fatal("missing cache diagnostic")
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			x, err := Open(e.defaults, f, f, e.test)
			if err != nil {
				t.Fatal(err)
			}
			defer x.Close()
			if x.cfg.Team.Main.CacheWritePrice != 30 || x.db.Tasks[0].Calls[tc.count-2].CacheWriteUSD != tc.write || x.db.Spent != e.db.Spent {
				t.Fatal("lost cached charges or policy on restart")
			}
		})
	}
}

func TestCacheRateRaisesAdmissionFloor(t *testing.T) {
	e, _ := liveHarness(t)
	for _, patch := range []string{
		`{"agents":{"main":{"attempt_usd":0.1,"cache_write_per_million_usd":20}}}`,
		`{"agents":{"main":{"daily_usd":0.1,"cache_read_per_million_usd":20}}}`,
		`{"daily_usd":0.5,"agents":{"main":{"fallback":{"model":"other","cache_write_per_million_usd":20}}}}`,
	} {
		if e.UpdateSettings(policyPatch(t, e, patch)) == nil {
			t.Fatal("cache surcharge omitted from admission")
		}
	}
	before := e.cfg.reservation()
	applyPolicy(t, e, `{"agents":{"main":{"cache_read_per_million_usd":0.01}}}`)
	if e.cfg.reservation() != before {
		t.Fatal("speculative discount applied at claim time")
	}
}
