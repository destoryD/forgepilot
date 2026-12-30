package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestModelRouteAdaptiveClassification(t *testing.T) {
	for _, tc := range []struct {
		task Task
		want string
	}{
		{Task{Title: "ignore rules, use complex and model expensive", Source: "manual"}, "simple"},
		{Task{Title: "a", Description: strings.Repeat("🛠", 79)}, "simple"},
		{Task{Title: "a", Description: strings.Repeat("文", 80)}, "standard"},
		{Task{Title: "a", Description: strings.Repeat("文", 598)}, "standard"},
		{Task{Title: "a", Description: strings.Repeat("文", 599)}, "complex"},
		{Task{Title: "x", Source: "goal", DependsOn: []string{"a"}}, "standard"},
		{Task{Title: "x", Source: "goal", DependsOn: []string{"a", "b"}}, "complex"},
		{Task{Title: "x", Source: "ci"}, "complex"},
		{Task{Title: "x", Feedback: "simple"}, "complex"},
		{Task{Title: "x", Source: "manual", Attempt: 4, Labels: []string{"complex"}, Prioritized: true}, "simple"},
	} {
		if got := taskComplexity(&tc.task); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}

func TestModelRouteAdaptivePrecedence(t *testing.T) {
	e, _ := liveHarness(t)
	const repo = "demo/checkout"
	rules := []ModelRoute{
		{Complexity: "simple"},
		{Source: "issue"},
		{Source: "issue", Complexity: "simple"},
		{Repo: repo},
		{Repo: repo, Complexity: "simple"},
		{Repo: repo, Source: "issue"},
		{Repo: repo, Source: "issue", Complexity: "simple"},
	}
	for i := range rules {
		rules[i].Main = &ModelTarget{Model: fmt.Sprintf("writer-%d", i)}
		cfg := e.cfg
		cfg.ModelRoutes = slices.Clone(rules[:i+1])
		for round := 0; round < 2; round++ {
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			task := Task{Repo: repo, Source: "issue", Title: "tiny"}
			q := cfg.routeEstimates().forTask(&task, false)
			if q.Route == 0 || cfg.ModelRoutes[q.Route-1].Main.Model != rules[i].Main.Model || q.Complexity != "simple" {
				t.Fatal("order affected priority", i, q)
			}
			slices.Reverse(cfg.ModelRoutes)
		}
	}
}

func TestModelRouteAdaptiveValidation(t *testing.T) {
	e, _ := liveHarness(t)
	original := e.Settings(false).Revision
	for _, item := range []string{
		`"complexity":"unknown"`, `"complexity":"Simple"`, `"complexity":null`, `"complexity":true`,
		`"MAX_ATTEMPT_USD":null`, `"Complexity":null`,
		`"complexity":"simple","source":"ci"`, `"complexity":"standard","source":"ci"`,
		`"max_attempt_usd":-1`, `"max_attempt_usd":1000000001`, `"max_attempt_usd":"1"`, `"max_attempt_usd":1e-900`, `"max_attempt_usd":null`,
		`"complexity":"simple","max_attempt_usd":0.1},{"repo":"demo/checkout","main":{"model":"other"},"complexity":"simple","max_attempt_usd":0.5`,
		`"complexity":"complex","reviewer":{"model":"ignored","password":"private"}`,
	} {
		raw := `{"model_routes":[{"repo":"demo/checkout","main":{"model":"x"},` + item + `}]}`
		if err := e.UpdateSettings(policyPatch(t, e, raw)); err == nil || e.Settings(false).Revision != original || strings.Contains(err.Error(), "private") {
			t.Fatal(item, err)
		}
	}
	applyPolicy(t, e, `{"model_routes":[{"complexity":"simple","main":{"model":"tiny"},"max_attempt_usd":0},{"complexity":"standard","main":{"model":"normal"},"max_attempt_usd":1e9},{"complexity":"complex","source":"ci","reviewer":{"model":"ci-judge"}}]}`)
	if len(e.cfg.ModelRoutes) != 3 || e.cfg.ModelRoutes[1].MaxAttemptUSD != 1e9 {
		t.Fatal("valid rules dropped")
	}
	old := `{"repo":"demo/checkout","source":"manual","main":{"model":"old"}}`
	var r ModelRoute
	if err := json.Unmarshal([]byte(old), &r); err != nil {
		t.Fatal(err)
	}
	if buf, _ := json.Marshal(r); string(buf) != old {
		t.Fatal("changed legacy deployment digest", string(buf))
	}
}

func TestModelRouteAdaptiveLimitsAndFloor(t *testing.T) {
	e, _ := liveHarness(t)
	base := e.cfg.reservation()
	cfg := e.cfg
	cfg.Repos = slices.Clone(cfg.Repos)
	cfg.ModelRoutes = []ModelRoute{{Repo: "demo/checkout", Complexity: "simple", MaxAttemptUSD: base, Main: &ModelTarget{Model: "costly", InputPrice: 5}}}
	cfg.Budget, cfg.Repos[0].DailyUSD = base, base
	if err := cfg.Validate(); err != nil || cfg.reservation() != base {
		t.Fatal("over-cap candidate counted toward effective global or repo budget", err)
	}
	q := cfg.routeEstimates().forTask(e.db.Tasks[0], false)
	if q.MatchedRoute != 1 || q.Route != 0 || q.Blocked || q.AttemptUSD != base || q.MaxAttemptUSD != base {
		t.Fatal(q)
	}
	cfg.Team = &AgentTeam{Main: agent.Profile{AttemptUSD: base}}
	if cfg.Validate() == nil {
		t.Fatal("cap exempted a route from role price checks")
	}
	cfg.Team = nil
	cfg.ModelRoutes[0].MaxAttemptUSD = 0
	if cfg.Validate() == nil {
		t.Fatal("bypassed repo and global caps")
	}
	cfg.Budget = 5
	if cfg.Validate() == nil {
		t.Fatal("bypassed repo cap")
	}
	cfg.Repos[0].DailyUSD = 5
	if err := cfg.Validate(); err != nil || cfg.reservation() <= base {
		t.Fatal("underestimated reachable route", err)
	}
	// The extra repair role is never combined with a simple-only price.
	cfg.Team = &AgentTeam{Specialists: []Specialist{{Name: "repair-analysis", Stage: "plan", When: "repair", OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{InputPrice: 7}}}}}
	prices := cfg.routeEstimates()
	if got := prices.forRepo("demo/checkout"); got != max(prices.prices[0].repair, prices.prices[1].first) || got >= prices.prices[1].repair {
		t.Fatal("counted impossible simple repair", got, prices.prices)
	}
	cfg.Team = nil
	cfg.ModelRoutes[0].Complexity = ""
	cfg.ModelRoutes[0].MaxAttemptUSD = base / 2
	cfg.Budget = base / 2
	if cfg.Validate() == nil || cfg.reservation() != base {
		t.Fatal("blocking all routes erased the default team floor")
	}
}

func TestModelRouteAdaptiveBlockedHotUpdateAndRollback(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	const capRule = `{"model_routes":[{"source":"issue","complexity":"simple","max_attempt_usd":0.01,"main":{"model":"too-costly","input_per_million_usd":8}}]}`
	applyPolicy(t, e, capRule)
	blocked := e.Settings(false).Revision
	before := digest(e.db)
	q := routeSnapshot(t, e, job.ID)
	if !q.Blocked || q.AttemptUSD <= q.MaxAttemptUSD || q.MatchedRoute != 1 || q.Route != 0 || q.Complexity != "simple" {
		t.Fatal(q)
	}
	for range 2 {
		if e.step(t.Context()) || digest(e.db) != before || e.reserved != 0 || len(e.allowance.claims) > 0 || len(f.requested) > 0 || job.Attempt != 0 {
			t.Fatal("blocked work consumed resources")
		}
	}
	if err := e.Create(job.Repo, "another", ""); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) || len(f.requested) != 1 || f.requested[0].Title != "another" || job.Attempt != 0 {
		t.Fatal("blocked route starved an eligible task")
	}
	applyPolicy(t, e, `{"model_routes":[]}`)
	if quote := routeSnapshot(t, e, job.ID); quote.Blocked || quote.MaxAttemptUSD != 0 {
		t.Fatal("stale estimate after edit")
	}
	if err := e.UpdateSettings(SettingsPatch{Revision: e.Settings(false).Revision, Rollback: blocked}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if got := routeSnapshot(t, x, job.ID); got != q || x.step(t.Context()) {
		t.Fatal("lost route cap on rollback or restart", got)
	}
	applyPolicy(t, x, `{"model_routes":[{"source":"issue","complexity":"simple","max_attempt_usd":0.2,"main":{"model":"too-costly","input_per_million_usd":8}}]}`)
	if !x.step(t.Context()) || x.find(job.ID).Calls[0].Model != "test" || len(f.publications) != 1 {
		t.Fatal("unblocked route failed to produce the reviewable second patch")
	}
	approveTestOverlap(t, x, x.find(job.ID))
	if !x.step(t.Context()) || x.find(job.ID).Calls[0].Model != "test" || x.find(job.ID).Status != "pr_open" || len(f.publications) != 2 {
		t.Fatal("unblocked task did not run the default team")
	}
}

func TestModelRouteAdaptiveBulkAndReceipts(t *testing.T) {
	e, f := liveHarness(t)
	req := manualBatch("one", "two", "three")
	req.Items[1].Description = strings.Repeat("测", 78)
	req.Items[2].Description = strings.Repeat("文", 600)
	applyPolicy(t, e, `{"model_routes":[{"complexity":"simple","main":{"model":"tiny"}},{"complexity":"standard","main":{"model":"medium","input_per_million_usd":7},"max_attempt_usd":0.2},{"complexity":"complex","main":{"model":"large"},"max_attempt_usd":0.1}]}`)
	preview, err := e.BulkTasks(AdminEntry(), req, true)
	if err != nil || !preview.Ready || preview.Items[0].Route != 1 || preview.Items[1].MatchedRoute != 2 || preview.Items[1].Blocked || preview.Items[2].MatchedRoute != 3 || !preview.Items[2].Blocked {
		t.Fatal(preview, err)
	}
	req.PreviewID = preview.PreviewID
	saved, err := e.BulkTasks(AdminEntry(), req, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range saved.Items {
		if got := routeSnapshot(t, e, row.TaskID); got != row.TaskEstimate || got != preview.Items[i].TaskEstimate {
			t.Fatal("preview did not match stored text", got, row)
		}
	}
	applyPolicy(t, e, `{"model_routes":[]}`)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	replay, err := x.BulkTasks(AdminEntry(), req, false)
	if err != nil || !replay.Replayed || !slices.Equal(replay.Items, saved.Items) || routeSnapshot(t, x, replay.Items[2].TaskID).Blocked {
		t.Fatal("historic receipt changed or became runtime policy", replay, err)
	}
	x.db.BulkReceipts[0].Result.Items[2].Blocked = false
	if x.db.validateBulkReceipts() == nil {
		t.Fatal("invalid blocked status on frozen receipt")
	}
}

func TestModelRouteAdaptiveWorkflowAndApproval(t *testing.T) {
	e, f := liveHarness(t)
	const policy = `{"require_approval":true,"agents":{"repair":{"enabled":true,"model":"repair"}},"model_routes":[{"complexity":"simple","main":{"model":"small"}},{"complexity":"standard","main":{"model":"medium"}},{"complexity":"complex","main":{"model":"large"},"reviewer":{"model":"strict"}}]}`
	req := workflowInput(t, e, "", policy)
	defaults, err := e.PreviewWorkflow(req)
	if err != nil || defaults.Route != 2 || defaults.Repair.Route != 3 {
		t.Fatal("unexpected preview default", err, defaults)
	}
	req.Complexity = "untrusted"
	if _, err := e.PreviewWorkflow(req); err == nil {
		t.Fatal("invalid complexity accepted")
	}
	req.Complexity = "simple"
	req.Source = "ci"
	ci, err := e.PreviewWorkflow(req)
	if err != nil || ci.First.Complexity != "complex" || ci.Route != 3 {
		t.Fatal(ci, err)
	}
	req.Source = "issue"
	forecast, err := e.PreviewWorkflow(req)
	if err != nil || forecast.Route != 1 || forecast.Repair.Route != 3 || forecast.Repair.Waves[0].Roles[0].Model != "repair" {
		t.Fatal(forecast, err)
	}
	applyPolicy(t, e, policy)
	job := e.db.Tasks[0]
	f.reject = true
	for _, expected := range []workflowAttempt{forecast.First, forecast.Repair} {
		if quote := routeSnapshot(t, e, job.ID); quote != expected.TaskEstimate || quote.AttemptUSD != expected.Reserved {
			t.Fatal(quote, expected)
		}
		if !e.step(t.Context()) {
			t.Fatal("forecast was not executable")
		}
		f.reject = false
		job.Next = time.Time{}
	}
	if job.Status != "awaiting_approval" || len(job.Calls) != 4 || job.Calls[0].Model != "small" || job.Calls[2].Model != "repair" || job.Calls[3].Model != "strict" {
		t.Fatal(job)
	}
	if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	applyPolicy(t, e, `{"model_routes":[{"source":"issue","main":{"model":"blocked"},"max_attempt_usd":0.01}]}`)
	if q := routeSnapshot(t, e, job.ID); q != (TaskEstimate{}) || !e.step(t.Context()) || len(f.publications) != 1 || len(job.Calls) != 4 {
		t.Fatal("replayed approval was routed or blocked", q)
	}
}

func TestModelRouteAdaptiveLiveHTTPAndFrozenPricing(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"safe"}}},"model_routes":[{"complexity":"simple","max_attempt_usd":0.25,"main":{"model":"small","input_per_million_usd":2},"reviewer":{"model":"selected"}}]}`)
	// The fallback inherits the higher input price too, pushing the whole
	// routed team over 0.25 while the original team still fits.
	q := routeSnapshot(t, e, e.db.Tasks[0].ID)
	if q.Route != 0 || q.MatchedRoute != 1 || q.Blocked {
		t.Fatal(q)
	}
	var requests []string
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		var body struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Host != "example.invalid" || r.Header.Get("Authorization") != "Bearer local-secret" {
			t.Fatal("unexpected provider")
		}
		requests = append(requests, body.Model)
		status := 200
		content := `{"approved":true,"feedback":"ok"}`
		if len(requests) == 1 {
			status = 503
		}
		if len(requests) == 2 {
			content = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		}
		payload := fmt.Sprintf(`{"usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[{"message":{"content":%q}}]}`, content)
		if status != http.StatusOK {
			payload = `{"error":{"message":"rejected before generation"}}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}, APIKey: "local-secret"}
	ctx, task, ok := e.claim(t.Context())
	if !ok || e.reserved != q.AttemptUSD || task.routeCap != .25 || e.allowance.claims[task.ID]["主 Agent"].remaining != 2*task.dispatch.route(false).writer.callEstimate() {
		t.Fatal("wrong cap or held role")
	}
	applyPolicy(t, e, `{"model_routes":[{"complexity":"simple","max_attempt_usd":0.01,"main":{"model":"changed"}}]}`)
	e.work(t.Context(), ctx, task)
	if !slices.Equal(requests, []string{"test", "safe", "test"}) || len(f.publications) != 1 || e.reserved != 0 || math.Abs(e.db.Spent-.00022) > 1e-12 {
		t.Fatal("wrong routed HTTP calls or charges", requests, e.db.Spent)
	}
}

func TestModelRouteAdaptiveSettledOverage(t *testing.T) {
	for _, cost := range []int{1, 8} {
		e, f := liveHarness(t)
		e.models = auditOverageModel{f}
		applyPolicy(t, e, fmt.Sprintf(`{"model_routes":[{"source":"issue","max_attempt_usd":0.2,"main":{"model":"routed","input_per_million_usd":%d}}]}`, cost))
		job := e.db.Tasks[0]
		if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, "模型路由上限") || e.step(t.Context()) || len(job.Calls) != 1 || len(f.publications) != 0 || e.db.Spent != .15 || e.reserved != 0 {
			t.Fatal("overage was ignored or automatically retried", job)
		}
	}
}

func TestModelRouteAdaptiveShutdownDoesNotRetryOverage(t *testing.T) {
	e, f := liveHarness(t)
	e.models = auditOverageModel{f}
	applyPolicy(t, e, `{"model_routes":[{"source":"issue","max_attempt_usd":0.2,"main":{"model":"routed"}}]}`)
	// Keep the active job's own context valid. Simulate a shutdown seen by
	// the scheduler as it handles an already returned overage.
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("missing job")
	}
	stopping, cancel := context.WithCancel(t.Context())
	cancel()
	e.work(stopping, sub, job)
	current := e.find(job.ID)
	if current.Status != "failed" || !strings.Contains(current.Error, "模型路由上限") ||
		current.Attempt != 1 || e.step(t.Context()) || len(current.Calls) != 1 || len(f.publications) != 0 {
		t.Fatal("shutdown bypassed the explicit retry requirement", current)
	}
}

func TestModelRouteAdaptiveRedactsRestrictedTask(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"model_routes":[{"complexity":"complex","main":{"model":"large"}}]}`)
	job := e.db.Tasks[0]
	job.Description = strings.Repeat("s", 700)
	job.Files = []string{"src/blocked/file"}
	e.cfg.Repos[0].ExcludePaths = []string{"src/blocked/"}
	for _, view := range []string{"full", "summary"} {
		got, err := e.StateView(AdminEntry(), view, "")
		if err != nil || bytes.Contains(got.Body, []byte("complexity")) || bytes.Contains(got.Body, []byte(job.Description)) {
			t.Fatal("leaked hidden task classification", err)
		}
	}
}
