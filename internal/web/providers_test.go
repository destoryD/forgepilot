package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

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
		for _, s := range []string{primary, secondary, backup, root, project, prompt, path, "private auth diagnostics", "private upstream failure", "unbound-private-model", "FORGEPILOT_PROVIDER"} {
			if strings.Contains(result, s) {
				t.Fatal("sensitive provider data returned", endpoint)
			}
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
	info := func() pilot.ProviderOverview {
		t.Helper()
		var out pilot.ProviderOverview
		if json.Unmarshal([]byte(api(root, "v1/providers", "", 200)), &out) != nil || len(out.Providers) != 2 || out.Mode != "live" {
			t.Fatal("overview")
		}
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
