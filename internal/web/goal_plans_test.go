package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Exercise the real authorization, accounting and protocol layers. This
// transport never hands a request to a socket or a real model provider.
type goalPlanTransport func(*http.Request) (*http.Response, error)

func (f goalPlanTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGoalPlanBudgetHTTP(t *testing.T) {
	const repo = "fixture/checkout"
	const brief = `{"repo":"fixture/checkout","title":"Reconcile payments"}`
	for _, limit := range []float64{.062655, .062656} {
		cfg := pilot.Defaults()
		cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "writer", "https://model.invalid/v1"
		cfg.InputPrice, cfg.OutputPrice = 2, 10
		cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{
			ContextKiB: 8, AttemptUSD: limit,
		}}}
		cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
		e := openTokenHistoryEngine(t, cfg, func(*http.Request) (*http.Response, error) {
			t.Fatal("a quote must not dispatch a model request")
			return nil, nil
		})
		h := Handler(e, fixtureRoot)
		reader, _, err := e.MintForRepos("reader", "viewer", 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"goals/plan/preview", "v1/goals/plan/preview"} {
			if body := accountHTTP(t, h, reader, path, brief, 403); strings.Contains(body, "0.062656") {
				t.Fatal("viewer received planning pricing")
			}
			if limit < .062656 {
				body := accountHTTP(t, h, fixtureRoot, path, brief, 409)
				if !strings.Contains(body, "$0.062656") || !strings.Contains(body, "规划角色单次预算上限") ||
					strings.Contains(body, "0.062655") || strings.Contains(body, "revision") {
					t.Fatal("unexpected fixed limit response", body)
				}
				continue
			}
			var q pilot.PlanQuote
			body := accountHTTP(t, h, fixtureRoot, path, brief, 200)
			if json.Unmarshal([]byte(body), &q) != nil || q.Estimate != limit || len(q.Revision) != 64 {
				t.Fatal("exact limit rejected or priced incorrectly")
			}
		}
	}
}

func TestGoalPlanHTTP(t *testing.T) {
	const (
		admin       = "fixture-admin-authentication"
		modelKey    = "fixture-only-model-key"
		key         = "fixture-goal-idempotency-key"
		repo        = "private/fixture"
		title       = "private-request-title"
		description = "private-request-description"
		model       = "brief-planner"
		step        = "private-step-details"
		prompt      = "private-agent-guidance"
		quotePath   = "goals/plan/preview"
		planPath    = "goals/plan"
		historyPath = "goals/plan/history"
	)
	for _, scenario := range []string{"success", "network failure", "invalid draft"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := pilot.Defaults()
			cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://provider.invalid/v1", "other-model"
			cfg.InputPrice, cfg.OutputPrice = 1, 1
			cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"private-sources/"}, Image: "sandbox", Command: []string{"check"}}}
			cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{
				Model: model, Prompt: prompt, InputPrice: 2, OutputPrice: 5, CacheReadPrice: 1, Fallback: &agent.Fallback{Model: "backup-model"},
			}}}
			calls := 0
			input := pilot.PlanInput{Repo: repo, GoalBrief: agent.GoalBrief{Title: title, Description: description}}
			tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				if calls != 1 || r.Method != http.MethodPost || r.URL.String() != cfg.Endpoint+"/chat/completions" || r.Header.Get("Authorization") != "Bearer "+modelKey {
					t.Fatal("unexpected generation, credential, endpoint, or retry")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range []string{admin, modelKey, key, repo, "private-sources/", prompt, "backup-model", "other-model", "file_excerpts", `"tools"`} {
					if bytes.Contains(body, []byte(s)) {
						t.Fatal("extra context or private configuration sent to model")
					}
				}
				var sent struct {
					Model     string
					Messages  []struct{ Role, Content string }
					MaxTokens int `json:"max_tokens"`
				}
				brief, _ := json.Marshal(input.GoalBrief)
				if json.Unmarshal(body, &sent) != nil || sent.Model != model || sent.MaxTokens != agent.GoalMaxTokens || len(sent.Messages) != 2 ||
					sent.Messages[0].Role != "system" || sent.Messages[1].Role != "user" || sent.Messages[1].Content != string(brief) {
					t.Fatal("unexpected planning payload")
				}
				if scenario == "network failure" {
					return nil, errors.New("private transport diagnostics " + admin + " " + modelKey + " " + title)
				}
				content := `{"steps":[{"title":"private-step-details","priority":true},{"title":"private-step-check","depends_on":[1]}]}`
				if scenario == "invalid draft" {
					content = `{"steps":[{"title":"private-step-details","command":"private transport diagnostics"}]}`
				}
				payload := fmt.Sprintf(`{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":40}}}`, content)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
			})
			var engine *pilot.Engine
			var handler http.Handler
			open := func() {
				t.Helper()
				// An accidental forge method invocation fails immediately.
				var offline struct{ pilot.Forge }
				client := &agent.Client{APIKey: modelKey, HTTPClient: &http.Client{Transport: tr}}
				e, err := pilot.Open(cfg, offline, client, func(context.Context, string, []string, map[string]string) (string, error) {
					t.Fatal("planning must not start sandbox jobs")
					return "", nil
				})
				if err != nil {
					t.Fatal(err)
				}
				engine, handler = e, Handler(e, admin)
			}
			open()
			defer func() { engine.Close() }()
			auth := map[string]string{"admin": admin}
			call := func(role, path, body string, status int) []byte {
				t.Helper()
				method := http.MethodGet
				if body != "" {
					method = http.MethodPost
				}
				r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
				if auth[role] != "" {
					r.Header.Set("Authorization", "Bearer "+auth[role])
				}
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-API-Version") != "1" {
					t.Fatalf("%s %s returned %d, wanted %d", role, path, w.Code, status)
				}
				out := w.Body.Bytes()
				if status >= 400 {
					var v map[string]string
					if json.Unmarshal(out, &v) != nil || v["code"] != errorCode(status) || v["error"] == "" || v["request_id"] == "" || v["request_id"] != w.Header().Get("X-Request-ID") {
						t.Fatal("invalid API error envelope")
					}
				}
				for _, token := range auth {
					if bytes.Contains(out, []byte(token)) {
						t.Fatal("access token reflected", path)
					}
				}
				if !strings.HasPrefix(path, "access/") && bytes.Contains(out, []byte("integration-user")) {
					t.Fatal("access identity exposed", path)
				}
				for _, hidden := range []string{modelKey, key, title, description, prompt, "private transport diagnostics", "provider.invalid", `"key_digest"`, `"request_digest"`, `"goal_plans"`} {
					if bytes.Contains(out, []byte(hidden)) {
						t.Fatal("secret, private request or internal record disclosed", path)
					}
				}
				if status >= 400 || !strings.HasSuffix(path, planPath) && !strings.HasSuffix(path, planPath+"/lookup") {
					if bytes.Contains(out, []byte(step)) {
						t.Fatal("draft disclosed outside successful request")
					}
				}
				return out
			}
			asJSON := func(v any) string {
				t.Helper()
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			call("anonymous", quotePath, asJSON(input), 401)
			call("anonymous", planPath+"/lookup", asJSON(input), 401)
			call("admin", planPath+"/lookup", asJSON(input), 404)
			call("anonymous", historyPath, "", 401)
			call("admin", quotePath, `{"repo":"private/fixture","title":"a","Title":"b"}`, 400)
			call("admin", quotePath, `{"repo":"private/fixture","title":"a","steps":[]}`, 400)
			call("admin", quotePath, `{"repo":"private/fixture","title":"fixture-only-model-key"}`, 409)
			call("admin", planPath, `{"confirm":true,"api_key":"bad"}`, 400)
			call("admin", planPath, `{"confirm":`, 400)
			var quote pilot.PlanQuote
			if json.Unmarshal(call("admin", "v1/"+quotePath, asJSON(input), 200), &quote) != nil || len(quote.Revision) != 64 || quote.Model != model || quote.Provider != "default" || quote.Remaining != cfg.Daily {
				t.Fatal("invalid planning quote")
			}
			wantEstimate := float64(2*(agent.GoalContextKiB*1024+2656)+5*agent.GoalMaxTokens) / 1e6
			if math.Abs(quote.Estimate-wantEstimate) > 1e-12 {
				t.Fatal("wrong reserve or extra fallback charge")
			}
			submit := pilot.PlanRequest{PlanInput: input, Revision: quote.Revision, Confirm: true, Key: key}
			for _, change := range []func(*pilot.PlanRequest){
				func(p *pilot.PlanRequest) { p.Confirm = false },
				func(p *pilot.PlanRequest) { p.Revision = strings.Repeat("0", 64) },
				func(p *pilot.PlanRequest) { p.Key = "too-short" },
				func(p *pilot.PlanRequest) { p.Title = "different request" },
			} {
				bad := submit
				change(&bad)
				call("admin", planPath, asJSON(bad), 409)
			}

			for _, role := range []string{"operator", "approver", "viewer"} {
				var grant struct{ Token string }
				body := fmt.Sprintf(`{"name":"integration-user","role":%q,"days":1}`, role)
				if json.Unmarshal(call("admin", "access/tokens", body, 200), &grant) != nil || grant.Token == "" {
					t.Fatal("could not create test grant")
				}
				auth[role] = grant.Token
				var me struct{ Role string }
				if json.Unmarshal(call(role, "access/me", "", 200), &me) != nil || me.Role != role {
					t.Fatal("wrong delegated identity")
				}
				call(role, quotePath, asJSON(input), 403)
				call(role, "v1/"+planPath, asJSON(submit), 403)
				call(role, historyPath, "", 403)
			}
			if calls != 0 || len(engine.PlanHistory()) != 0 {
				t.Fatal("preflight or denied request invoked the planner")
			}

			status, expected, estimate := 200, 410e-6, false
			if scenario != "success" {
				status = 409
			}
			if scenario == "network failure" {
				expected, estimate = wantEstimate, true
			}
			check := func(replayed bool) {
				t.Helper()
				raw := call("admin", planPath, asJSON(submit), status)
				if status == 200 {
					var v pilot.PlanResult
					if json.Unmarshal(raw, &v) != nil || v.Estimated || v.Replayed != replayed || v.Model != model || v.Remaining != cfg.Daily ||
						math.Abs(v.Cost-expected) > 1e-12 || len(v.Steps) != 2 || !v.Steps[0].Priority || v.Steps[0].Title != step ||
						!slices.Equal(v.Steps[1].DependsOn, []int{1}) {
						t.Fatal("wrong AI plan result or replay")
					}
				} else if !bytes.Contains(raw, []byte(fmt.Sprintf("$%.6f", expected))) || estimate != bytes.Contains(raw, []byte("按估算")) {
					t.Fatal("failure did not distinguish billed and estimated cost")
				}
				if calls != 1 {
					t.Fatal("duplicate generation")
				}
			}
			check(false)
			check(true)
			if status == 200 {
				var saved pilot.PlanResult
				if json.Unmarshal(call("admin", "v1/"+planPath+"/lookup", asJSON(input), 200), &saved) != nil || !saved.Replayed || len(saved.Steps) != 2 || calls != 1 {
					t.Fatal("lookup lost draft or invoked model")
				}
			} else {
				call("admin", planPath+"/lookup", asJSON(input), 404)
			}
			conflict := submit
			conflict.Description = "new requirements"
			call("admin", planPath, asJSON(conflict), 409)
			for _, role := range []string{"operator", "approver", "viewer"} {
				call(role, planPath, asJSON(submit), 403)
				call(role, planPath+"/lookup", asJSON(input), 403)
				call(role, "v1/"+historyPath, "", 403)
				call(role, "state", "", 200)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			open()
			check(true)

			raw := call("admin", "v1/"+historyPath, "", 200)
			for _, name := range []string{"title", "description", "steps", "actor_id", "idempotency_key", "revision"} {
				if bytes.Contains(raw, []byte(`"`+name+`"`)) {
					t.Fatal("private information in history", name)
				}
			}
			var history struct{ Plans []pilot.PlanRecord }
			if json.Unmarshal(raw, &history) != nil || len(history.Plans) != 1 {
				t.Fatal("missing or duplicated history")
			}
			p := history.Plans[0]
			if p.Repo != repo || p.Call.Stage != "goal" || p.Call.Model != model || p.Estimated != estimate || p.Call.Fallback || math.Abs(p.Call.Cost-expected) > 1e-12 ||
				p.Estimate != quote.Estimate || status == 200 && p.Call.Status != "ok" || status != 200 && p.Call.Status != "failed" {
				t.Fatal("incorrect planning record")
			}
			if !estimate && (p.Call.Usage != (agent.Usage{Input: 100, Output: 50, CacheRead: 40}) || p.Call.CacheReadUSD != 40e-6) {
				t.Fatal("lost reported usage")
			}

			var state struct {
				pilot.State
				Running    int     `json:"running"`
				Reserved   float64 `json:"reserved_usd"`
				RepoLimits map[string]struct {
					Spent float64 `json:"spent_usd"`
				} `json:"repo_limits"`
			}
			if json.Unmarshal(call("admin", "state", "", 200), &state) != nil || state.Today != 0 || state.PRs != 0 || len(state.Tasks) != 0 || state.Running != 0 || state.Reserved != 0 ||
				math.Abs(state.Spent-expected) > 1e-12 || math.Abs(state.RepoLimits[repo].Spent-expected) > 1e-12 || math.Abs(state.RoleSpend["planner"]-expected) > 1e-12 {
				t.Fatal("planning incorrectly enqueued work, held quota or charged twice")
			}
			call("admin", "state?view=summary", "", 200)
			var board pilot.GoalBoard
			if json.Unmarshal(call("admin", "goals", "", 200), &board) != nil || len(board.Goals) != 0 || board.Remaining != cfg.Daily {
				t.Fatal("planning created a goal")
			}
			_, audit := engine.AccessList()
			paid := 0
			for _, record := range audit {
				if record.Action == "goal.plan" {
					paid++
				}
			}
			if calls != 1 || paid != 1 {
				t.Fatal("duplicate request or audit")
			}
		})
	}
}
