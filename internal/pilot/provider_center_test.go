package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func catalogResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func providerEngine(t *testing.T, tr settingsTransport) *Engine {
	t.Helper()
	e, _ := liveHarness(t)
	e.models = &agent.Client{BaseURL: e.cfg.Endpoint, APIKey: "private-first", HTTPClient: &http.Client{Transport: tr}}
	return e
}

func requirePrivateOverview(t *testing.T, value any, extra ...string) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range append([]string{"private-", "FORGEPILOT_", "https://", "demo/checkout", "upstream-body"}, extra...) {
		if strings.Contains(string(b), marker) {
			t.Fatal("overview exposed private metadata")
		}
	}
}

func TestProviderOverviewBindingsAndPrivacy(t *testing.T) {
	e := providerEngine(t, func(*http.Request) (*http.Response, error) { t.Fatal("GET must be offline"); return nil, nil })
	e.cfg.Providers = []Provider{
		{ID: "alt", Protocol: "gemini", Endpoint: "https://gemini.invalid:8443/private-path/v1"},
		{ID: "public", Protocol: "anthropic", Endpoint: "https://anonymous.invalid/v1", Anonymous: true},
		{ID: "idle", Endpoint: "https://unused.invalid/v1"},
	}
	e.SetProviderKeys(map[string]string{"alt": "private-alt", "public": "private-unused"})
	e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, "private-first", "private-extra")})
	applyPolicy(t, e, `{
      "agents":{
        "main":{"model":"writer","prompt":"private-instructions","fallback":{"provider":"alt","model":"gemini-backup"}},
        "planner":{"enabled":true,"provider":"alt","model":"models/brain","fallback":{"model":"rescue"}},
        "repair":{"enabled":true,"model":"fix"},
        "reviewer":{"provider":"public","model":"critic"},
        "specialists":[
          {"name":"Second","stage":"review","enabled":true,"model":"local-review","when":"repair"},
          {"name":"Disabled","stage":"plan","enabled":false,"model":"should-not-bind"}
        ]
      },
      "model_routes":[
        {"source":"issue","main":{"provider":"public","model":"routed"},"reviewer":{"provider":"","model":"judge"}},
        {"source":"manual","reviewer":{"model":"critic-manual"}}
      ]
    }`)
	view := e.ProviderOverview()
	if view.Mode != "live" || len(view.Providers) != 4 {
		t.Fatal("invalid provider count")
	}
	a, b, c, d := view.Providers[0], view.Providers[1], view.Providers[2], view.Providers[3]
	if a.ID != "default" || a.Protocol != "openai" || a.Host != "example.invalid" || a.Anonymous || a.Keys.Total != 2 || a.Keys.Preferred != 1 ||
		b.ID != "alt" || b.Protocol != "gemini" || b.Host != "gemini.invalid:8443" || b.Anonymous || b.Keys.Total != 1 ||
		c.ID != "public" || !c.Anonymous || c.Protocol != "anthropic" || c.Keys.Total != 0 ||
		d.ID != "idle" || d.Anonymous || d.Keys.Total != 0 || d.Bindings == nil || len(d.Bindings) != 0 {
		t.Fatal("deployment order, protocol, host or key summary mismatch")
	}
	var actual []string
	for _, p := range view.Providers {
		if p.Checking || p.LastCheck != nil {
			t.Fatal("read triggered a check")
		}
		for _, b := range p.Bindings {
			if b.Matched != nil {
				t.Fatal("unchecked binding received a result")
			}
			actual = append(actual, fmt.Sprintf("%s:%s:%s:%s:%t:%d", p.ID, b.Name, b.Stage, b.Model, b.Fallback, b.Route))
		}
	}
	expected := []string{
		"default:主 Agent:code:writer:false:0",
		"default:规划:plan:rescue:true:0",
		"default:Second:review:local-review:false:0",
		"default:返修:code:fix:false:0",
		"default:审查:review:judge:false:1",
		"alt:主 Agent:code:gemini-backup:true:0",
		"alt:规划:plan:models/brain:false:0",
		"alt:规划:goal:models/brain:false:0",
		"alt:主 Agent:code:gemini-backup:true:1",
		"public:审查:review:critic:false:0",
		"public:主 Agent:code:routed:false:1",
		"public:审查:review:critic-manual:false:2",
	}
	if !slices.Equal(actual, expected) {
		t.Fatalf("unexpected role bindings: %v", actual)
	}
	requirePrivateOverview(t, view, "should-not-bind")
	e.cfg.Team.Main.Model = "bad-private-extra-name"
	e.cfg.Team.Specialists[0].Name = "private-alt"
	e.cfg.Endpoint = "https://private-user:private-pass@primary.invalid/private-route?token=private-query"
	requirePrivateOverview(t, e.ProviderOverview())
}

func TestProviderOverviewRetainedUsage(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{ID: "other", Anonymous: true, Endpoint: "https://other.invalid"}}
	task := &Task{ID: "private-id", Title: "private-task", Archived: true, Cost: 999}
	for i := 20; i >= 1; i-- {
		call := CallRecord{Provider: "default", Model: "private-model", Status: "ok", Cost: 1, CacheReadUSD: .125, CacheWriteUSD: .25,
			Usage: agent.Usage{Input: 100, Output: 10, CacheRead: 20, CacheWrite: 5}, Duration: int64(i)}
		if i == 1 {
			call.Status = "failed"
			call.Estimated = true
		}
		task.Calls = append(task.Calls, call)
	}
	task.Calls = append(task.Calls,
		CallRecord{Provider: "default", Status: "failed", Estimated: true, Cost: 3},
		CallRecord{Provider: "default", Status: "simulated", Cost: 100},
		CallRecord{Provider: "private-deleted", Status: "failed", Cost: 2, Duration: 3},
		CallRecord{Status: "ok", Cost: 5, Duration: 12})
	e.db.Tasks = []*Task{task}
	e.db.History = map[string][]AttemptRecord{task.ID: {{Cost: 999, Calls: 99}}}
	e.db.Plans = []planReceipt{
		{PlanRecord: PlanRecord{Call: CallRecord{Provider: "default", Status: "running"}}},
		{PlanRecord: PlanRecord{Estimated: true, Estimate: 2, Call: CallRecord{Provider: "default", Status: "interrupted", Duration: 888, Cost: 2}}},
		{PlanRecord: PlanRecord{Estimate: 10, Call: CallRecord{Provider: "other", Status: "ok", Duration: 0, Cost: 1, Usage: agent.Usage{Input: 3, Output: 1, CacheRead: 4}}}},
	}
	view := e.ProviderOverview()
	want := ProviderUsage{Calls: 22, UsageCalls: 20, CacheReportedCalls: 20, Errors: 3, Estimated: 3, PlanningCalls: 1, Input: 2000, Output: 200, CacheRead: 400, CacheWrite: 100,
		Cost: 25, CacheReadUSD: 2.5, CacheWriteUSD: 5, DurationSamples: 20, P50: 10, P95: 19}
	if got := view.Providers[0].Usage; got != want {
		t.Fatalf("default totals = %+v", got)
	}
	if got := view.Providers[1].Usage; got != (ProviderUsage{Calls: 1, UsageCalls: 1, PlanningCalls: 1, Cost: 1, Input: 3, Output: 1, DurationSamples: 1}) {
		t.Fatalf("planning totals = %+v", got)
	}
	if got := view.Unassigned; got != (ProviderUsage{Calls: 2, Errors: 1, Cost: 7, DurationSamples: 2, P50: 3, P95: 12}) {
		t.Fatalf("unassigned totals = %+v", got)
	}
	requirePrivateOverview(t, view)
}

func TestProviderCheckCatalogAndCooldown(t *testing.T) {
	var requests int
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != "GET" || r.Body != nil || r.URL.Path != "/v1/models" || r.URL.Host != "example.invalid" {
			t.Fatal("unexpected network operation")
		}
		switch r.Header.Get("Authorization") {
		case "Bearer private-first":
			return catalogResponse(401, "upstream-body"), nil
		case "Bearer private-second":
			return catalogResponse(429, "upstream-body"), nil
		case "Bearer private-third":
			return catalogResponse(200, `{"data":[{"id":"writer"},{"id":"writer"},{"id":"private-catalog-only"}]}`), nil
		default:
			t.Fatal("wrong key")
		}
		return nil, nil
	})
	e.cfg.Model, e.cfg.Reviewer = "writer", "critic"
	e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, "private-first", "private-second", "private-third")})
	original := digest(e.db)
	for _, bad := range []string{"", "DEFAULT", "https://example.invalid", "private-unknown", "default "} {
		if _, err := e.CheckProvider(t.Context(), bad); !errors.Is(err, ErrProviderUnknown) {
			t.Fatal("unknown provider reached transport")
		}
	}
	if requests != 0 || len(e.providerChecks) != 0 {
		t.Fatal("allocated an unknown check")
	}
	got, err := e.CheckProvider(t.Context(), "default")
	if err != nil || requests != 3 || got.LastCheck == nil || got.LastCheck.Status != "ok" || got.LastCheck.KeyNumber != 3 || got.LastCheck.Limited || got.LastCheck.ModelCount != 2 ||
		got.LastCheck.RetryAt.Sub(got.LastCheck.At) != providerCooldown || got.Checking || got.Keys != (ProviderKeys{Total: 3, Preferred: 3, Rejected: 1, Limited: 1, Switches: 2}) {
		t.Fatal("catalog result or key health incorrect")
	}
	if len(got.Bindings) != 2 || got.Bindings[0].Matched == nil || !*got.Bindings[0].Matched || got.Bindings[1].Matched == nil || *got.Bindings[1].Matched {
		t.Fatal("expected one match and one miss")
	}
	requirePrivateOverview(t, got)
	*got.Bindings[0].Matched = false
	got.LastCheck.Status = "changed"
	fresh := e.ProviderOverview().Providers[0]
	if fresh.LastCheck.Status != "ok" || !*fresh.Bindings[0].Matched || digest(e.db) != original {
		t.Fatal("mutable or persisted result")
	}
	if _, err := e.CheckProvider(t.Context(), "default"); !errors.Is(err, ErrProviderCooldown) || requests != 3 {
		t.Fatal("missing cooldown")
	}
	if _, err := e.ModelCatalog(t.Context(), ""); err != nil || requests != 4 {
		t.Fatal("original catalog changed")
	}
	demo := offline(t)
	if v := demo.ProviderOverview(); v.Mode != "demo" || v.Message == "" || v.Providers == nil || len(v.Providers) != 0 {
		t.Fatal("demo exposed providers")
	}
	if _, err := demo.CheckProvider(t.Context(), "default"); !errors.Is(err, ErrProviderDemo) {
		t.Fatal("demo authorized catalog")
	}
}

func TestProviderCheckConcurrentSettingsAndProviderIsolation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var count atomic.Int32
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		count.Add(1)
		if r.Method != "GET" {
			return nil, errors.New("attempted generation")
		}
		if r.URL.Host == "public.invalid" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Goog-Api-Key") != "" {
				return nil, errors.New("credential leak")
			}
			return catalogResponse(200, `{"models":[{"name":"models/public"}]}`), nil
		}
		close(entered)
		select {
		case <-release:
			return catalogResponse(200, `{"data":[{"id":"test"},{"id":"after"}]}`), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	e.cfg.Providers = []Provider{{ID: "public", Anonymous: true, Protocol: "gemini", Endpoint: "https://public.invalid/v1"}}
	applyPolicy(t, e, `{"agents":{"reviewer":{"model":"models/public","provider":"public"}}}`)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := e.CheckProvider(ctx, "default"); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first provider did not start")
	}
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !e.ProviderOverview().Providers[0].Checking {
				t.Error("missing active status")
			}
			if _, err := e.CheckProvider(ctx, "default"); !errors.Is(err, ErrProviderBusy) {
				t.Error("same-id check was not blocked")
			}
		}()
	}
	wg.Wait()
	second, err := e.CheckProvider(ctx, "public")
	if err != nil || second.LastCheck == nil || second.LastCheck.ModelCount != 1 || len(second.Bindings) != 1 ||
		second.Bindings[0].Matched == nil || !*second.Bindings[0].Matched {
		t.Fatal("other provider check blocked or Gemini normalization lost")
	}
	applyPolicy(t, e, `{"model":"after"}`)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p := e.ProviderOverview().Providers[0]
	if p.Checking || p.LastCheck == nil || p.LastCheck.Status != "ok" || p.Bindings[0].Model != "after" ||
		p.Bindings[0].Matched != nil || count.Load() != 2 {
		t.Fatal("concurrent settings attributed to old check")
	}
}

func TestProviderCheckLimitsAndFailures(t *testing.T) {
	var items []map[string]string
	for i := 0; i <= providerCatalogLimit; i++ {
		items = append(items, map[string]string{"id": fmt.Sprintf("model-%04d", i)})
	}
	raw, _ := json.Marshal(map[string]any{"data": items})
	code, body := 200, string(raw)
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		return catalogResponse(code, body), nil
	})
	e.cfg.Model, e.cfg.Reviewer = "model-0001", "not-confirmed"
	run := func(ctx context.Context) ProviderSummary {
		// Advance the per-provider deadline without sleeping in a test.
		prior := e.providerChecks["default"]
		prior.until = time.Time{}
		if e.providerChecks != nil {
			e.providerChecks["default"] = prior
		}
		p, err := e.CheckProvider(ctx, "default")
		if err != nil || p.LastCheck == nil || p.Checking {
			t.Fatal("check did not settle")
		}
		requirePrivateOverview(t, p)
		return p
	}
	p := run(t.Context())
	if !p.LastCheck.Limited || p.LastCheck.ModelCount != providerCatalogLimit || p.Bindings[1].Matched != nil ||
		p.Bindings[0].Matched == nil || !*p.Bindings[0].Matched {
		t.Fatal("truncated lists must not imply missing models")
	}
	code, body = 404, "upstream-body"
	if p = run(t.Context()); p.LastCheck.Status != "unsupported" || p.LastCheck.ModelCount != 0 || p.Bindings[0].Matched != nil {
		t.Fatal("unsupported catalog treated as match data")
	}
	code, body = 503, "upstream-body private-error"
	if p = run(t.Context()); p.LastCheck.Status != "failed" || p.LastCheck.ModelCount != 0 || p.Bindings[0].Matched != nil {
		t.Fatal("failure retained old matches")
	}
	if _, err := e.CheckProvider(t.Context(), "default"); !errors.Is(err, ErrProviderCooldown) {
		t.Fatal("failed check omitted cooldown")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p = run(ctx); p.LastCheck.Status != "failed" || p.Checking {
		t.Fatal("canceled check retained a busy slot")
	}
}
