package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func tokenReportFixture(t *testing.T, model *httptest.Server) (*planIndexForge, func() (*pilot.Engine, http.Handler)) {
	t.Helper()
	cfg := pilot.Defaults()
	cfg.Data, cfg.Mode, cfg.Endpoint = t.TempDir(), "live", model.URL+"/v1"
	cfg.Model, cfg.Reviewer, cfg.Retries = "writer", "critic", 0
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Workflow = &pilot.Workflow{PauseReviewFailure: true}
	cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "planner"}}}
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	forge := &planIndexForge{files: map[string]string{"src/x": "old"}}
	client := &agent.Client{APIKey: "local-model-key", HTTPClient: model.Client()}
	open := func() (*pilot.Engine, http.Handler) {
		t.Helper()
		e, err := pilot.Open(cfg, forge, client, func(context.Context, string, []string, map[string]string) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		return e, Handler(e, fixtureRoot)
	}
	return forge, open
}

func readTokenProvider(t *testing.T, h http.Handler, endpoint string) pilot.ProviderSummary {
	t.Helper()
	raw := accountHTTP(t, h, fixtureRoot, endpoint, "", 200)
	checkProviderUsageFields(t, raw, false)
	var summary pilot.ProviderOverview
	if err := json.Unmarshal([]byte(raw), &summary); err != nil || len(summary.Providers) != 1 ||
		summary.Providers[0].ID != "default" || summary.Unassigned != (pilot.ProviderUsage{}) {
		t.Fatal("incorrect provider assignment", err)
	}
	return summary.Providers[0]
}

// Use the real client on loopback, a temporary ledger and the authenticated
// report handler. The rejected review ends the task without publishing a PR.
func TestTokenUsageReportAfterRestart(t *testing.T) {
	const repo, other = "demo/checkout", "demo/other"
	type usage struct {
		Input  int `json:"prompt_tokens"`
		Output int `json:"completion_tokens"`
		Read   int `json:"cache_read_tokens"`
		Write  int `json:"cache_write_tokens"`
	}
	replies := []struct {
		model, stage, answer string
		tokens               usage
	}{
		{"planner", "goal", `{"steps":[{"title":"private-draft"}]}`, usage{121, 22, 41, 2}},
		{"planner", "plan", `{"advice":"private-analysis"}`, usage{242, 33, 51, 3}},
		{"writer", "code", `{"summary":"fix","edits":[{"path":"src/x","before":"old","after":"new"}]}`, usage{363, 44, 62, 4}},
		{"critic", "review", `{"approved":false,"feedback":"private-feedback"}`, usage{484, 55, 73, 5}},
	}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(requests.Add(1)) - 1
		var req struct{ Model string }
		if i >= len(replies) || r.Method != "POST" || r.URL.Path != "/v1/chat/completions" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != replies[i].model {
			t.Errorf("unexpected local model request %d", i)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		u := replies[i].tokens
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d,"cache_write_tokens":%d}}}`, replies[i].answer, u.Input, u.Output, u.Read, u.Write)
	}))
	defer model.Close()
	forge, open := tokenReportFixture(t, model)
	e, h := open()
	defer func() { e.Close() }()
	mint := func(name string) string {
		t.Helper()
		token, _, err := e.MintForRepos("viewer", "viewer", 1, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	viewer, outside := mint(repo), mint(other)
	const brief = `{"repo":"demo/checkout","title":"private-brief"}`
	var quote pilot.PlanQuote
	if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, "goals/plan/preview", brief, 200)), &quote) != nil || quote.Revision == "" {
		t.Fatal("missing preview")
	}
	request := fmt.Sprintf(`{"repo":"demo/checkout","title":"private-brief","revision":%q,"idempotency_key":"local-token-usage-fixture","confirm":true}`, quote.Revision)
	accountHTTP(t, h, fixtureRoot, "goals/plan", request, 200)
	path := queueGateTask(t, h)
	runReviewDecision(t, e, h, path)

	// Decode the public names used by the browser independently of the Go
	// model types. Cache reads/writes must remain subsets of prompt tokens.
	type receipt struct {
		Stage, Model, Provider, Status string
		Time                           time.Time
		Usage                          usage
		Cost                           float64 `json:"cost_usd"`
		ReadUSD                        float64 `json:"cache_read_usd"`
		WriteUSD                       float64 `json:"cache_write_usd"`
	}
	var saved []receipt
	for _, endpoint := range []string{"state?view=report", "v1/state?view=report"} {
		if saved != nil {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, h = open()
		}
		history := strings.Replace(endpoint, "state?view=report", "tokens/history", 1)
		get := goalReader(t, h)
		tag := ""
		for _, token := range []string{fixtureRoot, viewer, outside} {
			summary := get(token, history, tag, 200)
			tag = summary.Header().Get("ETag")
			get(token, history, tag, 304)
			checkTokenHistoryScope(t, summary.Body.String(), token == fixtureRoot, token != outside, repo)
			raw := accountHTTP(t, h, token, endpoint, "", 200)
			var report struct {
				View  string
				Tasks []struct {
					ID, Repo string
					Calls    []receipt `json:"agent_calls"`
				}
				Plans []struct {
					Repo string
					Call receipt
				} `json:"planning_calls"`
			}
			if json.Unmarshal([]byte(raw), &report) != nil || report.View != "report" {
				t.Fatal("invalid report")
			}
			for _, s := range []string{"private-brief", "private-draft", "private-analysis", "private-feedback", "local-model-key", model.URL} {
				if strings.Contains(raw, s) {
					t.Fatal("private data in report", s)
				}
			}
			if token != fixtureRoot && strings.Contains(raw, "planning_calls") {
				t.Fatal("independent planning exposed to a viewer")
			}
			if token == outside {
				if len(report.Tasks) != 0 || strings.Contains(raw, repo) || strings.Contains(raw, "prompt_tokens") {
					t.Fatal("usage crossed repository scope")
				}
				continue
			}
			if len(report.Tasks) != 1 || report.Tasks[0].Repo != repo || "tasks/"+report.Tasks[0].ID != path {
				t.Fatal("missing task")
			}
			calls := report.Tasks[0].Calls
			if token == viewer {
				if !slices.Equal(calls, saved[1:]) {
					t.Fatal("viewer received different task usage")
				}
				continue
			}
			if len(report.Plans) != 1 || report.Plans[0].Repo != repo || len(calls) != 3 {
				t.Fatal("missing or duplicate receipts")
			}
			all := append([]receipt{report.Plans[0].Call}, calls...)
			for i, c := range all {
				want, u := replies[i], replies[i].tokens
				if c.Time.IsZero() || c.Stage != want.stage || c.Model != want.model || c.Provider != "default" || c.Status != "ok" ||
					c.Usage != u || c.Cost != float64(u.Input+u.Output)/1e6 || c.ReadUSD != float64(u.Read)/1e6 || c.WriteUSD != float64(u.Write)/1e6 {
					t.Fatalf("unexpected %s receipt: %+v", want.stage, c)
				}
			}
			if saved != nil && !slices.Equal(all, saved) {
				t.Fatal("receipt changed on restart")
			}
			saved = all
		}
		get(fixtureRoot, history+"?repo=demo/checkout", "", 400)
		accountHTTP(t, h, "", history, "", 401)
		// The planner has two bindings and two distinct calls. Count each
		// receipt once, including the independent goal generation.
		p := readTokenProvider(t, h, strings.Replace(endpoint, "state?view=report", "providers", 1))
		groups := providerGroups(t, p)
		planner := groups["planner"]
		if len(groups) != 3 || planner.Calls != 2 || planner.PlanningCalls != 1 || planner.UsageCalls != 2 ||
			planner.CacheReportedCalls != 2 || planner.Input != 363 || planner.Output != 55 || planner.CacheRead != 92 ||
			planner.CacheWrite != 5 || math.Abs(planner.Cost-.000418) > 1e-12 || groups["critic"].Errors != 0 ||
			groups["critic"].Calls != 1 || groups["writer"].Calls != 1 ||
			p.Usage.Calls != 4 || p.Usage.UsageCalls != 4 || p.Usage.CacheReportedCalls != 4 || p.Usage.PlanningCalls != 1 ||
			p.Usage.Input != 1210 || p.Usage.Output != 154 || p.Usage.CacheRead != 227 || p.Usage.CacheWrite != 14 {
			t.Fatal("planning and task usage did not share the correct model group")
		}
	}
	if int(requests.Load()) != len(replies) || forge.snapshots != 1 {
		t.Fatal("reading reports or restarting repeated work")
	}
}

func TestTokenCacheCoverageAfterRestart(t *testing.T) {
	const repo = "demo/checkout"
	replies := []struct{ answer, split string }{
		{`{"advice":"describe"}`, `,"prompt_tokens_details":{"cached_tokens":0}`},
		{`{"summary":"fix","edits":[{"path":"src/x","before":"old","after":"new"}]}`, ""},
		{`{"approved":false,"feedback":"review"}`, `,"prompt_tokens_details":{"cached_tokens":10}`},
	}
	var requests, catalogs atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			catalogs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"planner"},{"id":"writer"},{"id":"critic"},{"id":"catalog-only"}]}`)
			return
		}
		i := int(requests.Add(1)) - 1
		if i >= len(replies) || r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Error("unexpected loopback request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":5%s}}`, replies[i].answer, replies[i].split)
	}))
	defer model.Close()
	_, open := tokenReportFixture(t, model)
	e, h := open()
	defer func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	}()
	outside, _, err := e.MintForRepos("viewer", "viewer", 1, []string{"demo/other"})
	if err != nil {
		t.Fatal(err)
	}
	runReviewDecision(t, e, h, queueGateTask(t, h))
	var previous pilot.ProviderSummary
	for pass := range 2 {
		if pass > 0 {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, h = open()
		}
		const route = "v1/state?view=report"
		if raw := accountHTTP(t, h, outside, route, "", 200); strings.Contains(raw, repo) || strings.Contains(raw, "cache_read_tokens") {
			t.Fatal("unrelated repository included")
		}
		var report struct {
			Tasks []struct {
				Calls []struct {
					Usage map[string]int `json:"usage"`
					Cost  float64        `json:"cost_usd"`
				} `json:"agent_calls"`
			}
		}
		if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, route, "", 200)), &report) != nil || len(report.Tasks) != 1 || len(report.Tasks[0].Calls) != 3 {
			t.Fatal("missing task usage")
		}
		for i, c := range report.Tasks[0].Calls {
			read, seen := c.Usage["cache_read_tokens"]
			_, wrote := c.Usage["cache_write_tokens"]
			if seen != (i != 1) || read != []int{0, 0, 10}[i] || wrote || c.Usage["prompt_tokens"] != 20 ||
				c.Usage["completion_tokens"] != 5 || math.Abs(c.Cost-.000025) > 1e-12 {
				t.Fatal("cache coverage or billing changed", pass, i, c)
			}
		}
		endpoint := []string{"providers", "v1/providers"}[pass]
		const check = `{"provider":"default"}`
		for _, raw := range []string{accountHTTP(t, h, outside, endpoint, "", 403),
			accountHTTP(t, h, outside, endpoint+"/check", check, 403)} {
			if strings.Contains(raw, "model_usage") || strings.Contains(raw, "cache_reported_calls") || strings.Contains(raw, "critic") {
				t.Fatal("provider usage exposed to a viewer")
			}
		}
		p := readTokenProvider(t, h, endpoint)
		groups := providerGroups(t, p)
		u := p.Usage
		if p.LastCheck != nil || int(catalogs.Load()) != pass || len(groups) != 3 || u.Calls != 3 ||
			u.UsageCalls != 3 || u.CacheReportedCalls != 2 || u.Input != 60 || u.Output != 15 || u.CacheRead != 10 ||
			u.CacheWrite != 0 || u.Errors != 0 || math.Abs(u.Cost-.000075) > 1e-12 {
			t.Fatal("provider cache coverage or local listing changed", pass, u)
		}
		for i, name := range []string{"planner", "writer", "critic"} {
			m := groups[name]
			if m.Calls != 1 || m.UsageCalls != 1 || m.CacheReportedCalls != []int{1, 0, 1}[i] ||
				m.Input != 20 || m.Output != 5 || m.CacheRead != []int64{0, 0, 10}[i] || m.CacheWrite != 0 ||
				m.Errors != 0 || m.DurationSamples != 1 || math.Abs(m.Cost-.000025) > 1e-12 {
				t.Fatal("incorrect per-model cache coverage", name, m)
			}
		}
		if pass > 0 && (previous.Usage != u || !maps.Equal(providerGroups(t, previous), groups)) {
			t.Fatal("provider usage changed on restart")
		}
		previous = p
		raw := accountHTTP(t, h, fixtureRoot, endpoint+"/check", check, 200)
		checkProviderUsageFields(t, raw, true)
		var checked pilot.ProviderSummary
		if json.Unmarshal([]byte(raw), &checked) != nil || checked.LastCheck == nil || checked.LastCheck.Status != "ok" ||
			checked.LastCheck.ModelCount != 4 || strings.Contains(raw, "catalog-only") || checked.Usage != u ||
			!maps.Equal(providerGroups(t, checked), groups) || int(catalogs.Load()) != pass+1 {
			t.Fatal("catalog check changed provider usage or exposed a remote model")
		}
	}
	if requests.Load() != 3 {
		t.Fatal("unexpected model request count", requests.Load())
	}
}

func checkTokenHistoryScope(t *testing.T, raw string, admin, allowed bool, repo string) {
	t.Helper()
	var h struct {
		View, Day, From, Mode string
		Planning, Partial     bool
		Rows                  []struct {
			Repo, Day, Kind                                                 string
			Input, Output, Read, Write, Calls, Estimated, Missing, Archived int
			Cost                                                            float64 `json:"cost_usd"`
		}
	}
	if json.Unmarshal([]byte(raw), &h) != nil || h.Rows == nil || h.View != "token_history" || h.Mode != "live" ||
		h.Partial || h.Planning != admin || h.From >= h.Day {
		t.Fatal("invalid token history", raw)
	}
	for _, str := range []string{"private", "token_archive", "local-model-key", "agent_calls", "model", "provider", "planner", "critic", "writer", "goal_plans", "task_id", "idempotency_key"} {
		if strings.Contains(raw, str) {
			t.Fatal("unexpected detail in token history", str)
		}
	}
	if !allowed {
		if len(h.Rows) > 0 || strings.Contains(raw, repo) {
			t.Fatal("cross-repository token history")
		}
		return
	}
	type sums struct{ input, output, read, write, calls int }
	want := map[string]sums{"task": {1089, 132, 186, 12, 3}}
	if admin {
		want["planning"] = sums{121, 22, 41, 2, 1}
	}
	for _, row := range h.Rows {
		v, ok := want[row.Kind]
		if !ok || row.Repo != repo || row.Day < h.From || row.Day > h.Day || row.Estimated+row.Missing+row.Archived != 0 ||
			math.Abs(row.Cost-float64(row.Input+row.Output)/1e6) > 1e-12 {
			t.Fatal("wrong coverage", row)
		}
		want[row.Kind] = sums{v.input - row.Input, v.output - row.Output, v.read - row.Read, v.write - row.Write, v.calls - row.Calls}
	}
	for _, v := range want {
		if v != (sums{}) {
			t.Fatal("unexpected totals", v)
		}
	}
}
