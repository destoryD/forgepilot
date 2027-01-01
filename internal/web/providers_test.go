package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// A Go zero value alone cannot distinguish a real zero from an absent
// counter, or an explicitly anonymous model from a missing model field.
func checkProviderUsageFields(t *testing.T, raw string, single bool) {
	t.Helper()
	check := func(usage map[string]any) {
		t.Helper()
		for _, key := range []string{"calls", "usage_calls", "cache_reported_calls", "errors", "estimated",
			"planning_calls", "rate_limit_retries", "prompt_tokens", "completion_tokens", "cache_read_tokens",
			"cache_write_tokens", "cost_usd", "cache_read_usd", "cache_write_usd", "duration_samples", "p50_ms", "p95_ms"} {
			if _, ok := usage[key].(float64); !ok {
				t.Fatal("missing numeric provider usage field", key)
			}
		}
		for _, key := range []string{"model", "model_usage"} {
			if _, ok := usage[key]; ok {
				t.Fatal("unexpected model detail in totals")
			}
		}
	}
	type row struct {
		Usage  map[string]any
		Models []struct {
			Model *string
			Usage map[string]any
		} `json:"model_usage"`
	}
	var response struct {
		row
		Providers  []row
		Unassigned map[string]any
	}
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	if single {
		response.Providers = []row{response.row}
	} else {
		check(response.Unassigned)
	}
	for _, p := range response.Providers {
		check(p.Usage)
		for _, m := range p.Models {
			if m.Model == nil {
				t.Fatal("model group must have an explicit name or empty string")
			}
			check(m.Usage)
		}
	}
}

func providerGroups(t *testing.T, p pilot.ProviderSummary) map[string]pilot.ProviderUsage {
	t.Helper()
	groups := map[string]pilot.ProviderUsage{}
	for _, m := range p.ModelUsage {
		if _, exists := groups[m.Model]; exists || m.Usage.Calls <= 0 {
			t.Fatal("duplicate or unused model in provider usage")
		}
		groups[m.Model] = m.Usage
	}
	return groups
}

func TestProviderCenterHTTP(t *testing.T) {
	const root = "deployment-administrator"
	const primary = "model-key-primary"
	const secondary = "model-key-alt"
	const backup = "model-key-standby"
	const check = `{"provider":"secondary"}`
	const prompt = "internal instructions"
	const path = "private-proxy-path"
	const project = "customer/project"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "writer", "https://primary.invalid/"+path
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Providers = []pilot.Provider{{ID: "secondary", Endpoint: "https://secondary.invalid/" + path, Protocol: "anthropic"}}
	cfg.ModelKeyEnvs = map[string][]string{"secondary": {"FORGEPILOT_PROVIDER_SECONDARY_KEY_2"}}
	cfg.Repos = []pilot.Repo{{Name: project, Base: "main", Paths: []string{"src/"}, Image: "sandbox", Command: []string{"check"}}}
	cfg.Team = &pilot.AgentTeam{Main: agent.Profile{Prompt: prompt}, Reviewer: agent.Profile{Provider: "secondary", Model: "review-as-configured"}}
	// The catalog still advertises one retired model. Neither it nor a
	// removed provider may reveal historical names through the new groups.
	at := time.Now().UTC().Add(-24 * time.Hour)
	task := &pilot.Task{ID: "1111111111111111", Repo: project, Base: "main", Branch: "fp/test",
		Title: "private-task-title", Source: "manual", Status: "failed", Attempt: 2, Max: 2,
		Created: at, Updated: at, Archived: true, Cost: 1, Calls: []pilot.CallRecord{
			{Time: at, Attempt: 1, Stage: "code", Provider: "former-provider", Model: "former-model",
				Status: "ok", Cost: .125, Duration: 9, Usage: agent.Usage{Input: 5, CacheRead: 5}},
			{Time: at, Attempt: 1, Stage: "review", Provider: "secondary", Model: "unbound-private-model",
				Status: "failed", Estimated: true, Cost: .125},
			{Time: at, Attempt: 2, Stage: "code", Provider: "secondary", Model: "old-private-model",
				Status: "ok", Cost: .25, Duration: 14, Usage: agent.Usage{Output: 2}},
			{Time: at, Attempt: 2, Stage: "review", Provider: "secondary", Model: "review-as-configured",
				Status: "ok", Cost: .5, CacheReadUSD: .125, CacheWriteUSD: .0625, Duration: 7,
				Usage: agent.Usage{Input: 10, Output: 2, CacheRead: 4, CacheWrite: 1}},
		}}
	raw, err := json.Marshal(pilot.State{Mode: "live", Schema: 10, Paused: true, Tasks: []*pilot.Task{task}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	n := 0
	transport := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Method != "GET" || r.URL.Path != "/"+path+"/models" || r.Body != nil && r.Body != http.NoBody {
			t.Fatal("unexpected network operation")
		}
		code, body := http.StatusOK, `{"data":[{"id":"review-as-configured"},{"id":"unbound-private-model"}],"has_more":false}`
		switch n {
		case 1, 2:
			if r.URL.Host != "secondary.invalid" || r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != []string{secondary, backup}[n-1] {
				t.Fatal("secondary credential mapping")
			}
			if n == 1 {
				code, body = 401, "private auth diagnostics"
			}
		case 3:
			if r.URL.Host != "primary.invalid" || r.Header.Get("Authorization") != "Bearer "+primary || r.Header.Get("x-api-key") != "" {
				t.Fatal("primary credential mapping")
			}
			code, body = 503, "private upstream failure"
		default:
			t.Fatal("unsolicited provider traffic")
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	var offline struct{ pilot.Forge }
	client := &agent.Client{APIKey: primary, HTTPClient: &http.Client{Transport: transport}}
	e, err := pilot.Open(cfg, offline, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("started job")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.SetProviderKeys(map[string]string{"secondary": secondary})
	pool, err := agent.NewKeyPool(secondary, []string{backup})
	if err != nil {
		t.Fatal(err)
	}
	e.SetProviderPools(map[string]*agent.KeyPool{"secondary": pool})
	h := Handler(e, root)
	api := func(token, endpoint, body string, status int) string {
		t.Helper()
		result := accountHTTP(t, h, token, endpoint, body, status)
		for _, s := range []string{primary, secondary, backup, root, project, prompt, path, "private auth diagnostics", "private upstream failure", "unbound-private-model", "FORGEPILOT_PROVIDER",
			"old-private-model", "former-provider", "former-model", task.Title, task.ID} {
			if strings.Contains(result, s) {
				t.Fatal("sensitive provider data returned", endpoint)
			}
		}
		if status == 200 {
			checkProviderUsageFields(t, result, body != "")
		} else if strings.Contains(result, "model_usage") || strings.Contains(result, "cache_reported_calls") {
			t.Fatal("usage returned on an unsuccessful provider request")
		}
		return result
	}
	for _, role := range []string{"viewer", "operator", "approver"} {
		for _, scope := range [][]string{nil, {project}} {
			key, _, err := e.MintForRepos(role, role, 1, scope)
			if err != nil {
				t.Fatal(err)
			}
			api(key, "providers", "", 403)
			api(key, "v1/providers/check", check, 403)
		}
	}
	api("", "v1/providers", "", 401)
	api("", "providers/check", check, 401)
	for _, body := range []string{"{}", `{"provider":null}`, `{"provider":" "}`, `{"provider":"default","url":"https://invalid.example/"}`, `{"provider":"secondary","Provider":"default"}`} {
		api(root, "providers/check", body, 400)
	}
	api(root, "v1/providers/check", `{"provider":"unknown"}`, 404)
	api(root, "providers/check", `{"provider":"https://secondary.invalid"}`, 404)
	checkUsage := func(p pilot.ProviderSummary) {
		t.Helper()
		groups := providerGroups(t, p)
		bound := pilot.ProviderUsage{Calls: 1, UsageCalls: 1, CacheReportedCalls: 1, Input: 10, Output: 2,
			CacheRead: 4, CacheWrite: 1, Cost: .5, CacheReadUSD: .125, CacheWriteUSD: .0625, DurationSamples: 1, P50: 7, P95: 7}
		other := pilot.ProviderUsage{Calls: 2, UsageCalls: 1, Errors: 1, Estimated: 1, Output: 2,
			Cost: .375, DurationSamples: 1, P50: 14, P95: 14}
		total := pilot.ProviderUsage{Calls: 3, UsageCalls: 2, CacheReportedCalls: 1, Errors: 1, Estimated: 1,
			Input: 10, Output: 4, CacheRead: 4, CacheWrite: 1, Cost: .875, CacheReadUSD: .125,
			CacheWriteUSD: .0625, DurationSamples: 2, P50: 7, P95: 14}
		if len(groups) != 2 || groups["review-as-configured"] != bound || groups[""] != other || p.Usage != total {
			t.Fatal("incorrect retained model groups or totals")
		}
	}
	info := func() pilot.ProviderOverview {
		t.Helper()
		var out pilot.ProviderOverview
		if json.Unmarshal([]byte(api(root, "v1/providers", "", 200)), &out) != nil || len(out.Providers) != 2 || out.Mode != "live" {
			t.Fatal("overview")
		}
		removed := pilot.ProviderUsage{Calls: 1, UsageCalls: 1, CacheReportedCalls: 1, Input: 5,
			CacheRead: 5, Cost: .125, DurationSamples: 1, P50: 9, P95: 9}
		if out.Unassigned != removed || len(out.Providers[0].ModelUsage) != 0 {
			t.Fatal("unassigned usage or unused model leaked into groups")
		}
		checkUsage(out.Providers[1])
		return out
	}
	before := info()
	if n != 0 || before.Providers[0].ID != "default" || before.Providers[1].LastCheck != nil || before.Providers[1].Keys.Total != 2 {
		t.Fatal("nonlocal overview or initial status")
	}
	tag, _ := e.Changes()
	var row pilot.ProviderSummary
	if json.Unmarshal([]byte(api(root, "providers/check", check, 200)), &row) != nil || row.LastCheck == nil || row.LastCheck.Status != "ok" || row.LastCheck.ModelCount != 2 || row.Keys.Preferred != 2 || row.Keys.Switches != 1 || row.Keys.Rejected != 1 || len(row.Bindings) != 1 || row.Bindings[0].Matched == nil || !*row.Bindings[0].Matched {
		t.Fatal("catalog and binding mismatch")
	}
	checkUsage(row)
	api(root, "v1/providers/check", check, 429)
	api(root, "v1/providers/check", `{"provider":"default"}`, 200)
	after := info()
	current, _ := e.Changes()
	if current != tag || n != 3 || after.Providers[0].LastCheck == nil || after.Providers[0].LastCheck.Status != "failed" || after.Providers[1].LastCheck.Status != "ok" || after.Providers[0].Usage.Calls != 0 {
		t.Fatal("check wrote state, lost snapshot or charged a generation")
	}
}

func TestProviderCenterDemo(t *testing.T) {
	_, h, _ := accountServer(t, "")
	var data pilot.ProviderOverview
	if json.Unmarshal([]byte(accountHTTP(t, h, "", "providers", "", 200)), &data) != nil || data.Mode != "demo" || data.Message == "" || data.Providers == nil || len(data.Providers) != 0 {
		t.Fatal("simulated provider data")
	}
	accountHTTP(t, h, "", "v1/providers/check", `{"provider":"default"}`, 409)
}
