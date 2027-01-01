package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestGoalPlanSDKReceiptsHTTP(t *testing.T) {
	const (
		plan     = "goals/plan"
		repo     = "private/fixture"
		apiKey   = "fixture-gateway-bearer"
		key      = "fixture-planning-request-key"
		rejected = `{"status":"rejected"}`
	)
	bound := "planner@" + strings.Repeat("a", 64)
	// docs/agents.md: the uncapped planner uses the goal input reserve
	// and output limit if an ambiguous JSON reply has neither counter.
	estimatedUsage := agent.Usage{Input: agent.GoalContextKiB*1024 + 2656, Output: agent.GoalMaxTokens}
	for _, tc := range []struct {
		name, model  string
		status       int
		body, reason string
		estimated    bool
		usage        agent.Usage
	}{
		{"bad request", "planner", 400, rejected, "request", false, agent.Usage{}},
		{"unavailable", bound, 429, rejected, "unavailable", false, agent.Usage{}},
		{"binding", bound, 412, rejected, "binding", false, agent.Usage{}},
		{"ambiguous", bound, 412, `{"status":"rejected","detail":"private-upstream-message"}`, "", true, estimatedUsage},
		{"empty response", bound, 412, "", "", true, agent.Usage{}},
		{"usage overrides rejection", bound, 412, `{"status":"rejected","usage":{"input_tokens":12,"output_tokens":7}}`, "", false, agent.Usage{Input: 12, Output: 7}},
		{"billed failure", bound, 200, `{"status":"failed","usage":{"input_tokens":7,"output_tokens":0}}`, "", false, agent.Usage{Input: 7}},
		{"unknown zero", bound, 502, `{"status":"unknown","usage":{"input_tokens":7,"output_tokens":0}}`, "", false, agent.Usage{Input: 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := pilot.Defaults()
			cfg.Mode, cfg.Data = "live", t.TempDir()
			cfg.Protocol, cfg.Endpoint, cfg.Model = agent.ProtocolAgentSDK, "https://gateway.invalid/v1", "writer"
			cfg.InputPrice, cfg.OutputPrice = 1, 2
			cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "sandbox", Command: []string{"check"}}}
			cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{Model: tc.model}}}
			input := pilot.PlanInput{Repo: repo, GoalBrief: agent.GoalBrief{Title: "private-plan-title", Description: "private-plan-description"}}
			calls := 0
			allowReplacement := false
			tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				var job struct{ Model, Input string }
				brief, err := json.Marshal(input.GoalBrief)
				if err != nil || (calls != 1 && !(calls == 2 && allowReplacement)) || r.Method != http.MethodPost || r.URL.String() != cfg.Endpoint+"/runs" ||
					r.Header.Get("Authorization") != "Bearer "+apiKey || json.NewDecoder(r.Body).Decode(&job) != nil ||
					job.Model != tc.model || job.Input != string(brief) {
					t.Fatal("unexpected SDK planning request or retry")
				}
				if allowReplacement {
					const body = `{"status":"completed","output":"{\"steps\":[{\"title\":\"Check totals\"}]}","usage":{"input_tokens":10,"output_tokens":5}}`
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			var engine *pilot.Engine
			var h http.Handler
			open := func() {
				t.Helper()
				client := &agent.Client{APIKey: apiKey, HTTPClient: &http.Client{Transport: tr}}
				e, err := pilot.Open(cfg, struct{ pilot.Forge }{}, client, func(context.Context, string, []string, map[string]string) (string, error) {
					t.Fatal("planning started a sandbox")
					return "", nil
				})
				if err != nil {
					t.Fatal(err)
				}
				engine, h = e, Handler(e, fixtureRoot)
			}
			open()
			defer func() { engine.Close() }()
			call := func(token, path, body string, status int) []byte {
				t.Helper()
				raw := accountHTTP(t, h, token, path, body, status)
				for _, hidden := range []string{fixtureRoot, apiKey, key, input.Title, input.Description, "gateway.invalid", "private-upstream-message", "key_digest", "request_digest", "goal_plans"} {
					if strings.Contains(raw, hidden) {
						t.Fatal("private data in", path)
					}
				}
				if token != fixtureRoot && (strings.Contains(raw, `"rejection"`) || strings.Contains(raw, token) && token != "") {
					t.Fatal("delegated response exposed a receipt or credential", path)
				}
				return []byte(raw)
			}
			preview, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			// No cache price overrides are configured for this planner.
			cost := func(u agent.Usage) float64 {
				return (float64(u.Input)*cfg.InputPrice + float64(u.Output)*cfg.OutputPrice) / 1e6
			}
			var quote pilot.PlanQuote
			if json.Unmarshal(call(fixtureRoot, plan+"/preview", string(preview), 200), &quote) != nil || quote.Model != tc.model || quote.Estimate != cost(estimatedUsage) || quote.Estimate <= 0 || calls != 0 {
				t.Fatal("invalid planning quote")
			}
			submit, err := json.Marshal(pilot.PlanRequest{PlanInput: input, Revision: quote.Revision, Key: key, Confirm: true})
			if err != nil {
				t.Fatal(err)
			}
			want := cost(tc.usage)
			if tc.estimated && tc.usage == (agent.Usage{}) {
				want = quote.Estimate
			}

			// Replaying the original key must preserve both the reason and the
			// charge, including when the service has reloaded its state.
			for i := 0; i < 3; i++ {
				if i == 2 {
					if err := engine.Close(); err != nil {
						t.Fatal(err)
					}
					open()
				}
				raw := string(call(fixtureRoot, plan, string(submit), 409))
				var failure map[string]string
				if json.Unmarshal([]byte(raw), &failure) != nil || failure["code"] != "conflict" ||
					failure["request_id"] == "" || failure["rejection"] != tc.reason {
					t.Fatal("incorrect planning failure fields", i, failure)
				}
				if _, marked := failure["rejection"]; marked != (tc.reason != "") {
					t.Fatal("ambiguous outcome marked safe to requote", i)
				}
				if calls != 1 || strings.Contains(raw, "未计费") != (tc.reason != "") || strings.Contains(raw, "按估算") != tc.estimated {
					t.Fatal("incorrect failure response or duplicate run", i)
				}
				var history struct {
					Plans []struct {
						Rejection json.RawMessage `json:"rejection"`
						Estimate  float64         `json:"estimate_usd"`
						Estimated bool
						Repo      string
						Call      pilot.CallRecord
					}
				}
				historyJSON := call(fixtureRoot, "v1/"+plan+"/history", "", 200)
				if json.Unmarshal(historyJSON, &history) != nil || len(history.Plans) != 1 {
					t.Fatal("missing or duplicated planning receipt")
				}
				p := history.Plans[0]
				// An unknown or billed outcome omits the key entirely, even null.
				if tc.reason == "" && p.Rejection != nil || tc.reason != "" && string(p.Rejection) != fmt.Sprintf("%q", tc.reason) {
					t.Fatal("wrong rejection field", i)
				}
				if p.Repo != repo || p.Estimate != quote.Estimate || p.Estimated != tc.estimated || p.Call.Model != tc.model ||
					p.Call.Stage != "goal" || p.Call.Status != "failed" || p.Call.Usage != tc.usage || math.Abs(p.Call.Cost-want) > 1e-12 ||
					p.Call.CacheReadUSD != 0 || p.Call.CacheWriteUSD != 0 || p.Call.Fallback {
					t.Fatal("incorrect receipt accounting", i)
				}
			}
			call(fixtureRoot, plan+"/lookup", string(preview), 404)
			changed := strings.Replace(string(submit), input.Title, "different plan request", 1)
			if raw := string(call(fixtureRoot, "v1/"+plan, changed, 409)); strings.Contains(raw, `"rejection"`) {
				t.Fatal("a different request cannot inherit an earlier rejection")
			}
			call("", plan+"/history", "", 401)
			for _, role := range []string{"viewer", "operator", "approver"} {
				var grant struct{ Token string }
				body := fmt.Sprintf(`{"name":"sdk-reader","role":%q,"days":1}`, role)
				if json.Unmarshal(call(fixtureRoot, "access/tokens", body, 200), &grant) != nil || grant.Token == "" {
					t.Fatal("missing test grant")
				}
				call(grant.Token, "v1/"+plan+"/history", "", 403)
				call(grant.Token, plan, string(submit), 403)
				call(grant.Token, "state", "", 200)
			}
			if m := engine.Metrics(); calls != 1 || m.Reserved != 0 || m.Active != 0 || m.Failed != 1 || math.Abs(m.Spent-want) > 1e-12 {
				t.Fatal("replay or unauthorized access changed quota or spend")
			}
			if tc.reason != "" {
				// The replacement requires a fresh quote, key and confirmation.
				// A later replay of the old key still identifies the original.
				if json.Unmarshal(call(fixtureRoot, plan+"/preview", string(preview), 200), &quote) != nil || calls != 1 {
					t.Fatal("failed to re-quote without generation")
				}
				next := pilot.PlanRequest{PlanInput: input, Revision: quote.Revision, Key: "fresh-planning-confirmation"}
				request := func(confirm bool) string {
					next.Confirm = confirm
					body, err := json.Marshal(next)
					if err != nil {
						t.Fatal(err)
					}
					return string(body)
				}
				if raw := string(call(fixtureRoot, plan, request(false), 409)); strings.Contains(raw, `"rejection"`) || calls != 1 {
					t.Fatal("missing confirmation reused the rejection or generated")
				}
				allowReplacement = true
				for _, replay := range []bool{false, true} {
					var result pilot.PlanResult
					if json.Unmarshal(call(fixtureRoot, "v1/"+plan, request(true), 200), &result) != nil ||
						result.Replayed != replay || len(result.Steps) != 1 || result.Estimated || calls != 2 ||
						math.Abs(result.Cost-.00002) > 1e-12 || math.Abs(engine.Metrics().Spent-.00002) > 1e-12 {
						t.Fatal("expected one charged replacement and an uncharged replay", calls, result)
					}
				}
				var old map[string]string
				if json.Unmarshal(call(fixtureRoot, plan, string(submit), 409), &old) != nil || old["rejection"] != tc.reason || calls != 2 {
					t.Fatal("old key no longer refers to its original receipt")
				}
			}
		})
	}
}
