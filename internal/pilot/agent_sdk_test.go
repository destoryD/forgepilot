package pilot

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func sdkGatewayConfig(c Config) Config {
	c.Protocol, c.Endpoint, c.Model, c.Reviewer = agent.ProtocolAgentSDK, "https://main.invalid/gateway/v1", "writer", "reviewer"
	c.Providers = []Provider{{ID: "partner", Protocol: agent.ProtocolAgentSDK, Endpoint: "https://partner.invalid/gateway/v1"}}
	c.Team = &AgentTeam{Main: agent.Profile{
		InputPrice: 2, OutputPrice: 3, CacheReadPrice: 1, CacheWritePrice: 4,
		Fallback: &agent.Fallback{Provider: "partner", Model: "backup"},
	}}
	return c
}

func TestAgentSDKDeployment(t *testing.T) {
	e, _ := liveHarness(t)
	cfg := sdkGatewayConfig(e.defaults)
	cfg.Team.Main.Model = "explicit"
	cfg.Team.Reviewer.Model = "explicit-review"
	if err := cfg.Validate(); err != nil {
		t.Fatal("offline validation", err)
	}
	primary := &agent.Client{APIKey: "primary-secret"}
	keys := map[string]string{"partner": "private-partner-key"}
	if CheckDeployment(cfg, primary, keys, nil) != nil || CheckDeployment(cfg, &agent.Client{}, keys, nil) == nil ||
		CheckDeployment(cfg, primary, nil, nil) == nil || CheckDeployment(cfg, primary, map[string]string{"partner": "   "}, nil) == nil {
		t.Fatal("deployment must check both gateway credentials")
	}
	for _, mode := range []string{"default", "review", "anonymous", "endpoint", "main", "fallback", "parameter", "specialist", "route", "inherited"} {
		t.Run(mode, func(t *testing.T) {
			c := sdkGatewayConfig(e.defaults)
			c.Team.Main.Model, c.Team.Reviewer.Model = "explicit", "explicit-review"
			switch mode {
			case "default":
				c.Model = "bad/alias"
			case "review":
				c.Reviewer = "bad/alias"
			case "anonymous":
				c.Providers[0].Anonymous = true
			case "endpoint":
				c.Providers[0].Endpoint = "http://remote.invalid/v1"
			case "main":
				c.Team.Main.Model = "bad/alias"
			case "fallback":
				c.Team.Main.Fallback.Model = "bad/alias"
			case "parameter":
				c.Protocol = "openai"
				c.Team.Main.TokenField = "max_tokens"
			case "specialist":
				c.Team.Specialists = []Specialist{{Name: "QA", Stage: "review", OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{Provider: "partner", Model: "!review"}}}}
			case "route":
				c.ModelRoutes = []ModelRoute{{Source: "issue", Main: &ModelTarget{Provider: &c.Providers[0].ID, Model: "bad/alias"}}}
			case "inherited":
				c.Protocol = "openai"
				c.Team.Main.Model = "bad/alias"
				c.Team.Reviewer = agent.Profile{Provider: "partner"}
				c.Reviewer = ""
			}
			if err := c.Validate(); err == nil {
				t.Fatal("accepted invalid SDK setting")
			}
		})
	}
}

func TestAgentSDKDispatchAndCosts(t *testing.T) {
	for _, mode := range []string{"ok", "rejected", "failed", "unknown", "unknown-metered", "unknown-zero", "unknown-missing", "billed-429", "async", "extra-tool"} {
		t.Run(mode, func(t *testing.T) {
			old, repo := liveHarness(t)
			cfg := sdkGatewayConfig(old.defaults)
			cfg.Data = t.TempDir()
			var calls []string
			rt := settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var body struct{ Model, Instructions, Input string }
				if json.NewDecoder(r.Body).Decode(&body) != nil || r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" || !json.Valid([]byte(body.Input)) || body.Instructions == "" {
					return nil, fmt.Errorf("invalid run request")
				}
				calls = append(calls, body.Model)
				host, key := "main.invalid", "primary-secret"
				if body.Model == "backup" {
					host, key = "partner.invalid", "private-partner-key"
				}
				if r.URL.Host != host || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("wrong SDK endpoint or credential")
				}
				reply := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if body.Model == "reviewer" {
					reply = `{"approved":true,"feedback":"ok"}`
				}
				const usage = `"usage":{"input_tokens":20,"output_tokens":8,"cache_read_tokens":4,"cache_write_tokens":3}`
				code, raw := 200, fmt.Sprintf(`{"status":"completed","output":%q,%s}`, reply, usage)
				if body.Model == "writer" {
					switch mode {
					case "rejected":
						code, raw = 503, `{"status":"rejected"}`
					case "unknown":
						code, raw = 502, `{"status":"unknown"}`
					case "unknown-metered":
						code, raw = 502, `{"status":"unknown",`+usage+`}`
					case "unknown-zero":
						code, raw = 502, `{"status":"unknown","usage":{"input_tokens":20,"output_tokens":0,"cache_read_tokens":4,"cache_write_tokens":3}}`
					case "unknown-missing":
						code, raw = 502, `{"status":"unknown","usage":{"input_tokens":20}}`
					case "failed":
						raw = `{"status":"failed","usage":{"input_tokens":7,"output_tokens":0}}`
					case "billed-429":
						code, raw = 429, `{"status":"rejected",`+usage+`}`
					case "async":
						code = 202
					case "extra-tool":
						raw = strings.Replace(raw, `"output":`, `"tools":[],"output":`, 1)
					}
				}
				return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			client := &agent.Client{APIKey: "primary-secret", HTTPClient: &http.Client{Transport: rt}}
			keys := map[string]string{"partner": "private-partner-key"}
			open := func() *Engine {
				x, err := OpenWithProviderKeys(cfg, repo, client, old.test, keys, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { x.Close() })
				return x
			}
			e := open()
			if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 || !e.step(t.Context()) {
				t.Fatal(n, err)
			}
			task := e.db.Tasks[0]
			var published int
			status, want, cost := "failed", []string{"writer"}, .000066
			switch mode {
			case "ok":
				status, want, cost, published = "pr_open", []string{"writer", "reviewer"}, .000094, 1
			case "rejected":
				status, want, cost, published = "pr_open", []string{"writer", "backup", "reviewer"}, .000092, 1
			case "failed":
				cost = .000014
			case "unknown-zero":
				cost = .000042 // 13 ordinary inputs, 4 reads, 3 writes
			case "unknown", "unknown-missing":
				cost = cfg.route(false).writer.callEstimate()
			case "extra-tool":
				cost = .000064 // invalid envelope cannot grant a cache discount
			}
			if task.Status != status || !slices.Equal(calls, want) || len(task.Calls) != len(want) || len(repo.publications) != published ||
				len(e.db.Inflight) != 0 || len(e.db.Pending) != 0 || e.step(t.Context()) || task.Calls[0].Estimated != (mode == "unknown" || mode == "unknown-missing") {
				t.Fatal(task.Status, task.Error, calls, task.Calls)
			}
			if mode == "rejected" && (!task.Calls[1].Fallback || task.Calls[1].Provider != "partner" || task.Calls[0].Cost != 0) {
				t.Fatal("invalid SDK failover")
			}
			checkCallSpend(t, cost, task.Cost, e.db.Spent)
			checkCallSpend(t, 0, e.reserved)
			callSnapshot(t, e)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			next := open()
			if next.step(t.Context()) || !slices.Equal(calls, want) || next.find(task.ID).Status != status {
				t.Fatal("restart resent a run", calls)
			}
			if mode == "unknown-metered" || mode == "unknown-zero" {
				output := 8
				if mode == "unknown-zero" {
					output = 0
				}
				for _, engine := range []*Engine{e, next} {
					job := engine.find(task.ID)
					if !job.interruptedCall() || len(job.Calls) != 1 {
						t.Fatal("unknown SDK outcome must stop the job")
					}
					rec := job.Calls[0]
					if rec.Estimated || rec.Usage != (agent.Usage{Input: 20, Output: output, CacheRead: 4, CacheWrite: 3}) {
						t.Fatal("lost SDK error usage", rec)
					}
					checkCallSpend(t, .000004, rec.CacheReadUSD)
					checkCallSpend(t, .000012, rec.CacheWriteUSD)
					checkCallSpend(t, cost, rec.Cost, job.Cost, engine.db.Spent, engine.db.RepoSpend[job.Repo], engine.db.RoleSpend["main"])
				}
			}
		})
	}
}
