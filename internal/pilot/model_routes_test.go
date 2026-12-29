package pilot

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestModelRoutePrecedenceAndIsolation(t *testing.T) {
	e, _ := liveHarness(t)
	second := e.cfg.Repos[0]
	second.Name = "demo/catalog"
	e.cfg.Repos = append(e.cfg.Repos, second)
	e.cfg.Providers = []Provider{{ID: "partner", Endpoint: "https://partner.invalid/v1"}}
	applyPolicy(t, e, `{
        "agents":{
            "main":{"model":"original","provider":"partner","fallback":{"model":"safe"}},
            "planner":{"enabled":true},
            "repair":{"enabled":true},
            "specialists":[{"enabled":true,"name":"extra","stage":"review"}]
        },
        "model_routes":[
            {"repo":"demo/checkout","source":"issue","reviewer":{"model":"combined-judge"}},
            {"source":"issue","main":{"model":"issue-main"}},
            {"repo":"demo/checkout","main":{"provider":"","model":"repo-main"},"reviewer":{"model":"repo-judge"}}
        ]
    }`)
	prices := e.cfg.routeEstimates()
	for _, tc := range []struct {
		repo, source               string
		index                      int
		writer, provider, reviewer string
	}{
		{"demo/checkout", "issue", 1, "original", "partner", "combined-judge"},
		{"demo/checkout", "manual", 3, "repo-main", "", "repo-judge"},
		{"demo/catalog", "issue", 2, "issue-main", "partner", "original"},
		{"demo/catalog", "manual", 0, "original", "partner", "original"},
		{"demo/checkout", "legacy", 3, "repo-main", "", "repo-judge"},
	} {
		got := prices.match(tc.repo, tc.source, "standard")
		cfg := e.cfg.withModelRoute(got)
		path := cfg.route(false)
		if got != tc.index || path.writer.profile.Model != tc.writer || path.writer.profile.Provider != tc.provider || path.after[0].profile.Model != tc.reviewer {
			t.Fatalf("wrong winning rule for %s %s", tc.repo, tc.source)
		}
		if path.before[0].profile.Model != "original" || path.after[1].profile.Model != "original" || cfg.route(true).writer.profile.Model != "original" || cfg.route(true).after[0].profile.Model != tc.reviewer || path.writer.fallback().profile.Model != "safe" {
			t.Fatal("routed a different role or changed fallback")
		}
	}
	if e.cfg.Team.Main.Model != "original" || e.cfg.activeRoute != nil {
		t.Fatal("modified base profiles")
	}
}

func TestModelRouteRejectsUnsupportedOrUnsafeOverrides(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{ID: "native", Endpoint: "https://native.invalid/v1beta", Protocol: "gemini"}}
	original := e.Settings(false).Revision
	for _, item := range []string{
		`{}`, `{"main":{"model":"x"}}`, `{"source":"issue"}`,
		`{"source":"manual","main":{"model":" "}}`,
		`{"repo":"Demo/checkout","main":{"model":"x"}}`,
		`{"repo":"demo/*","main":{"model":"x"}}`,
		`{"source":"webhook","main":{"model":"x"}}`,
		`{"source":"manual","main":{"model":"x"}},{"source":"manual","reviewer":{"model":"y"}}`,
		`{"source":"goal","main":{"model":"x","provider":"unknown"}}`,
		`{"source":"issue","main":{"model":"../x","provider":"native"}}`,
		`{"source":"issue","main":{"model":"x","provider":"native","cache_write_per_million_usd":2}}`,
		`{"source":"issue","main":{"model":"x","max_concurrency":2}}`,
		`{"source":"issue","main":{"model":"x","attempt_usd":20}}`,
		`{"source":"issue","main":{"model":"x","fallback":{"model":"back"}}}`,
		`{"source":"issue","reviewer":{"model":"x","api_key":"DO_NOT_ECHO"}}`,
		`{"source":"issue","reviewer":{"model":"x","endpoint":"https://else.invalid"}}`,
		`{"source":"issue","require_approval":false,"main":{"model":"x"}}`,
		`{"source":"manual","main":{"model":"x","input_per_million_usd":0.8}}`,
		`{"source":"manual","reviewer":{"model":"x","cache_read_per_million_usd":0.5}}`,
		`{"source":"manual","main":{"model":"x","cache_write_per_million_usd":1000000001}}`,
	} {
		err := e.UpdateSettings(policyPatch(t, e, `{"model_routes":[`+item+`]}`))
		if err == nil || strings.Contains(err.Error(), "DO_NOT_ECHO") || e.Settings(false).Revision != original {
			t.Fatal("unsafe route accepted or disclosed", item)
		}
	}
	for _, patch := range []string{
		`{"model_routes":null}`,
		`{"agents":{"main":{"reasoning_effort":"low"}},"model_routes":[{"source":"ci","main":{"provider":"native","model":"x"}}]}`,
		`{"agents":{"main":{"fallback":{"provider":"native","model":"models/x"}}},"model_routes":[{"source":"ci","main":{"provider":"native","model":"x"}}]}`,
		`{"agents":{"main":{"output_per_million_usd":4}},"model_routes":[{"source":"ci","main":{"model":"x","output_per_million_usd":3}}]}`,
		`{"agents":{"reviewer":{"cache_read_per_million_usd":2}},"model_routes":[{"source":"ci","reviewer":{"model":"x","cache_read_per_million_usd":1}}]}`,
	} {
		if e.UpdateSettings(policyPatch(t, e, patch)) == nil {
			t.Fatal("accepted conflicting route", patch)
		}
	}
	cfg := e.cfg
	cfg.ModelRoutes = make([]ModelRoute, maxModelRoutes+1)
	if cfg.Validate() == nil {
		t.Fatal("accepted excessive routes")
	}
}

func TestModelRouteBudgetScopes(t *testing.T) {
	e, _ := liveHarness(t)
	repo := e.cfg.Repos[0]
	floor := e.cfg.reservation()
	repo.Name = "demo/other"
	repo.DailyUSD = floor
	e.cfg.Repos = append(e.cfg.Repos, repo)
	const rule = `"model_routes":[{"repo":"demo/checkout","source":"issue","main":{"model":"pricey","input_per_million_usd":8}}]`
	for _, limit := range []string{`"daily_usd":0.2`, `"agents":{"main":{"daily_usd":0.1}}`, `"agents":{"main":{"attempt_usd":0.1}}`, `"agents":{"main":{"attempt_usd":0.5,"fallback":{"model":"safe"}}}`} {
		if e.UpdateSettings(policyPatch(t, e, "{"+limit+","+rule+"}")) == nil {
			t.Fatal("a routed attempt bypassed budget", limit)
		}
	}
	e.cfg.Repos[0].DailyUSD = floor
	if e.UpdateSettings(policyPatch(t, e, "{"+rule+"}")) == nil {
		t.Fatal("routed price bypassed repo cap")
	}
	e.cfg.Repos[0].DailyUSD = 1
	applyPolicy(t, e, "{"+rule+"}")
	prices := e.cfg.routeEstimates()
	want := floor + 7*float64(48*1024+2656)/1e6
	if math.Abs(e.cfg.reservation()-want) > 1e-12 || prices.forRepo(repo.Name) != floor {
		t.Fatal("cross-repository cost leakage")
	}
	// A blocked expensive issue must not block a cheaper queued manual task.
	e.db.Spent = e.cfg.Budget - floor - 0.000001
	if err := e.Create(e.cfg.Repos[0].Name, "another change", ""); err != nil {
		t.Fatal(err)
	}
	sub, task, ok := e.claim(t.Context())
	if !ok || task.Source != "manual" || e.reserved != floor {
		t.Fatal("failed to dispatch affordable task")
	}
	if err := e.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	e.work(t.Context(), sub, task)
	if e.step(t.Context()) {
		t.Fatal("started over-budget expensive issue")
	}
}

func routeSnapshot(t *testing.T, e *Engine, id string) TaskEstimate {
	t.Helper()
	b, err := e.View()
	var v struct {
		Estimates map[string]TaskEstimate `json:"task_estimates"`
	}
	if err != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("cannot read estimate")
	}
	result, found := v.Estimates[id]
	if !found {
		t.Fatal("no estimate for queued task")
	}
	return result
}

func TestModelRouteConditionalRolesAndApproval(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{
        "require_approval":true,
        "agents":{"repair":{"enabled":true,"model":"repair"},"specialists":[
            {"name":"initial","enabled":true,"when":"first","stage":"review","model":"initial"},
            {"name":"followup","enabled":true,"when":"repair","stage":"review","model":"followup","input_per_million_usd":2}
        ]},
        "model_routes":[{"source":"issue","main":{"model":"writer","input_per_million_usd":4},"reviewer":{"model":"second"}}]
    }`)
	job := e.db.Tasks[0]
	const codeIn = 48*1024 + 2656
	const reviewIn = 64*1024 + 2656
	const first = (4*codeIn + 8192 + 2*(reviewIn+1536)) / 1e6
	const repair = (codeIn + 8192 + 3*reviewIn + 2*1536) / 1e6
	f.reject = true
	for i, want := range []float64{first, repair} {
		choice := routeSnapshot(t, e, job.ID)
		if choice.Route != 1 || math.Abs(choice.AttemptUSD-want) > 1e-12 {
			t.Fatal("wrong queued estimate", choice)
		}
		sub, task, ok := e.claim(t.Context())
		if !ok || e.reserved != choice.AttemptUSD {
			t.Fatal("claim diverged from forecast")
		}
		holds := e.allowance.claims[job.ID]
		if len(holds) != 3 || (holds["主 Agent"] != nil) != (i == 0) || (holds["initial"] != nil) != (i == 0) || (holds["返修"] != nil) != (i == 1) {
			t.Fatal("wrong role slots")
		}
		e.work(t.Context(), sub, task)
		f.reject = false
		job.Next = time.Time{}
	}
	if job.Status != "awaiting_approval" || len(f.publications) > 0 || job.Calls[0].Model != "writer" || job.Calls[1].Model != "second" || job.Calls[2].Model != "repair" || job.Calls[3].Model != "second" || job.Calls[4].Model != "followup" {
		t.Fatal("conditional execution mismatch")
	}
	if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	if routeSnapshot(t, e, job.ID) != (TaskEstimate{}) {
		t.Fatal("routed approval replay reserved a model")
	}
	paid := job.Cost
	if !e.step(t.Context()) || job.Cost != paid || len(f.publications) != 1 || len(f.requested) != 2 {
		t.Fatal("approval replay ran generation")
	}
}

func TestModelRouteFrozenDispatchAndProviderFailover(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			e, f := liveHarness(t)
			e.cfg.Providers = []Provider{{ID: "native", Endpoint: "https://native.invalid/v1beta", Protocol: "gemini"}}
			e.SetProviderKeys(map[string]string{"native": "private-gemini"})
			applyPolicy(t, e, `{"agents":{"main":{"max_concurrency":1,"fallback":{"model":"safe"}}},"model_routes":[{"source":"issue","main":{"provider":"native","model":"models/fast","input_per_million_usd":2,"cache_read_per_million_usd":1,"output_per_million_usd":3},"reviewer":{"model":"routed-check","input_per_million_usd":4}}]}`)
			calls := 0
			tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
				key := r.Header.Get("Authorization") + r.Header.Get("x-goog-api-key")
				reply := func(code int, s string) (*http.Response, error) {
					return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(s))}, nil
				}
				if r.Method == "GET" {
					if r.URL.Host == "native.invalid" && key == "private-gemini" {
						return reply(200, `{"models":[{"name":"models/fast"}]}`)
					}
					if key != "Bearer private-default" {
						t.Fatal("unknown catalog endpoint")
					}
					return reply(200, `{"data":[{"id":"test"},{"id":"safe"},{"id":"routed-check"}]}`)
				}
				calls++
				content := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if calls == 1 {
					if key != "private-gemini" || r.URL.String() != "https://native.invalid/v1beta/models/fast:generateContent" {
						t.Fatal("wrong routed model or credentials")
					}
					if fail {
						return reply(503, "provider detail")
					}
					return reply(200, fmt.Sprintf(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%q}]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":50,"candidatesTokenCount":10}}`, content))
				}
				var body struct{ Model string }
				if key != "Bearer private-default" || r.URL.Host != "example.invalid" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Fatal("wrong default provider")
				}
				if fail && calls == 2 {
					if body.Model != "safe" {
						t.Fatal("lost fallback")
					}
				} else {
					if body.Model != "routed-check" {
						t.Fatal("lost reviewer override")
					}
					content = `{"approved":true,"feedback":"ok"}`
				}
				return reply(200, fmt.Sprintf(`{"usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[{"message":{"content":%q}}]}`, content))
			})
			e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}, APIKey: "private-default"}
			checks, err := e.Diagnose(t.Context())
			if err != nil || calls != 0 || !strings.Contains(fmt.Sprint(checks), "路由 1 · 主 Agent") {
				t.Fatal("routed model missing from diagnostics")
			}
			sub, task, ok := e.claim(t.Context())
			if !ok {
				t.Fatal("no dispatch")
			}
			hold := e.allowance.claims[task.ID]["主 Agent"]
			if hold.slot != "main" || math.Abs(hold.remaining-2*(2*(48*1024+2656)+3*8192)/1e6) > 1e-12 {
				t.Fatal("fallback reserve or role slot")
			}
			// Editing the same list while a worker is active must never mutate
			// its profiles, prices, authorization or fallback behavior.
			applyPolicy(t, e, `{"model_routes":[{"source":"issue","main":{"model":"edited"}}],"agents":{"main":{"model":"changed"}}}`)
			e.work(t.Context(), sub, task)
			job := e.find(task.ID)
			want := 590e-6
			if fail {
				want = 640e-6
			}
			if math.Abs(job.Cost-want) > 1e-12 || len(f.publications) != 1 || e.reserved > 1e-12 || e.db.RoleSpend["reviewer"] != 410e-6 || e.cfg.ModelRoutes[0].Main.Model != "edited" {
				t.Fatal("incorrect routed cost, publication or frozen snapshot", job.Cost, want)
			}
			if job.Calls[0].Model != "models/fast" || job.Calls[0].Provider != "native" || job.Calls[1].Fallback != fail {
				t.Fatal("missing routed calls")
			}
		})
	}
}

func TestModelRouteClearPersistAndRollback(t *testing.T) {
	e, f := liveHarness(t)
	cfg := e.defaults
	cfg.ModelRoutes = []ModelRoute{{Source: "issue", Main: &ModelTarget{Model: "old"}}}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	old := x.Settings(false).Revision
	applyPolicy(t, x, `{"model_routes":[]}`)
	if len(x.cfg.ModelRoutes) != 0 || len(x.defaults.ModelRoutes) != 1 {
		t.Fatal("clear mutated deployment")
	}
	if err = x.Close(); err != nil {
		t.Fatal(err)
	}
	y, err := Open(cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer y.Close()
	if len(y.cfg.ModelRoutes) != 0 {
		t.Fatal("clear disappeared after restart")
	}
	preview, err := y.PreviewVersion(old)
	if err != nil || !strings.Contains(string(preview.Changes["model_routes"]), "old") {
		t.Fatal("lost version preview")
	}
	if err = y.UpdateSettings(SettingsPatch{Revision: y.Settings(false).Revision, Rollback: old}); err != nil || len(y.cfg.ModelRoutes) != 1 || y.cfg.ModelRoutes[0].Main.Model != "old" {
		t.Fatal("rollback failed", err)
	}
}

func TestModelRouteSharedConcurrency(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{ID: "native", Endpoint: "https://native.invalid/v1beta", Protocol: "gemini"}}
	applyPolicy(t, e, `{
		"model_concurrency":1,"agents":{"main":{"max_concurrency":1}},
		"model_routes":[
			{"source":"issue","main":{"model":"models/fast","provider":"native"}},
			{"source":"manual","reviewer":{"model":"fast","provider":"native"}}
		]
	}`)
	if err := e.Create("demo/checkout", "Manual task", ""); err != nil {
		t.Fatal(err)
	}
	ctx1, one, ok := e.claim(t.Context())
	if !ok || one.Source != "issue" {
		t.Fatal("issue claim")
	}
	ctx2, two, ok := e.claim(t.Context())
	if !ok || two.Source != "manual" {
		t.Fatal("manual claim")
	}
	release, err := e.acquireModel(ctx1, one, one.dispatch.route(false).writer)
	if err != nil {
		t.Fatal(err)
	}
	// The manual task's main role uses a distinct model but shares a role
	// slot. Its reviewer uses the same normalized Gemini model ID.
	path := two.dispatch.route(false)
	for _, role := range []role{path.writer, path.after[0]} {
		if _, err := e.waitModel(ctx2, two, role, 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "并发") {
			t.Fatal("bypassed concurrency through route", role.name, err)
		}
	}
	release()
	free, err := e.waitModel(ctx2, two, path.after[0], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	free()
	for _, job := range []Task{one, two} {
		if err = e.Action(job.ID, "cancel"); err != nil {
			t.Fatal(err)
		}
	}
	e.work(t.Context(), ctx1, one)
	e.work(t.Context(), ctx2, two)
	if len(e.allowance.seats) != 0 || len(e.allowance.claims) != 0 || e.reserved != 0 || e.db.Spent != 0 {
		t.Fatal("cancelled route leaked a seat or billed a claim")
	}
}

func TestModelRouteSharedDailyAllowance(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{
		"agents":{"main":{"daily_usd":0.16}},
		"model_routes":[{"source":"issue","main":{"model":"pricey","input_per_million_usd":2}}]
	}`)
	if err := e.Create("demo/checkout", "Manual task", ""); err != nil {
		t.Fatal(err)
	}
	ctx, task, ok := e.claim(t.Context())
	if !ok || task.Source != "issue" {
		t.Fatal("missing routed issue")
	}
	if _, _, ok := e.claim(t.Context()); ok {
		t.Fatal("manual task bypassed routed role budget")
	}
	if err := e.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	e.work(t.Context(), ctx, task)
	if !e.step(t.Context()) {
		t.Fatal("cancelled task retained daily allowance")
	}
}

func TestModelRouteScopedEstimates(t *testing.T) {
	e, _ := liveHarness(t)
	base := e.cfg.reservation()
	other := e.cfg.Repos[0]
	other.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, other)
	applyPolicy(t, e, `{"model_routes":[{"repo":"demo/checkout","main":{"model":"expensive","input_per_million_usd":2}}]}`)
	if err := e.Create(other.Name, "Manual task", ""); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{other.Name, "demo/removed"} {
		actor := AccessEntry{Scope: "selected", Repositories: []string{repo}}
		_, data, err := e.ViewFor(actor, "")
		var view struct {
			Estimates map[string]TaskEstimate `json:"task_estimates"`
			Amount    float64                 `json:"attempt_usd"`
		}
		if err != nil || json.Unmarshal(data, &view) != nil {
			t.Fatal("cannot read scoped estimates", err)
		}
		if repo == other.Name {
			want := TaskEstimate{AttemptUSD: base, Complexity: "simple"}
			if view.Amount != base || len(view.Estimates) != 1 || view.Estimates[e.db.Tasks[0].ID] != want {
				t.Fatal("other repo visible or affecting scope", view)
			}
		} else if len(view.Estimates) != 0 || view.Amount != 0 {
			t.Fatal("stale grant exposes model estimates", view)
		}
	}
}

func TestModelRouteDemo(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"model_routes":[{"source":"todo","main":{"model":"mock-writer"},"reviewer":{"model":"mock-review"}}]}`)
	if n, err := e.ScanRepository(t.Context(), "todo", "demo/checkout"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	job := e.db.Tasks[0]
	if got := routeSnapshot(t, e, job.ID); got.Route != 1 || got.AttemptUSD != 0 {
		t.Fatal("demo route estimate", got)
	}
	if !e.step(t.Context()) || len(job.Calls) != 2 || job.Calls[0].Model != "mock-writer" || job.Calls[1].Model != "mock-review" || job.Cost != 0 {
		t.Fatal("demo route execution", job.Calls)
	}
}
