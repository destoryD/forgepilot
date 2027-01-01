package web

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestAgentSDKOutputLimitsHTTP(t *testing.T) {
	const sdkKey, nativeKey, spareKey = "fixture-gateway-token", "fixture-native-token", "fixture-spare-token"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model = "live", t.TempDir(), "alpha"
	cfg.Protocol, cfg.Endpoint = agent.ProtocolAgentSDK, "https://gateway.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "test/project", Base: "main", Paths: []string{"src/"}, Image: "sandbox", Command: []string{"check"}}}
	cfg.Providers = []pilot.Provider{{ID: "native", Protocol: "openai", Endpoint: "https://native.invalid/v1"}}
	cfg.ModelKeyEnvs = map[string][]string{"native": {"FORGEPILOT_PROVIDER_NATIVE_KEY_2"}}
	var endpoint, credential, catalog string
	requests := 0
	tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != endpoint+"/models" || r.Body != nil && r.Body != http.NoBody ||
			r.Header.Get("Authorization") != "Bearer "+credential {
			t.Fatal("expected only an authenticated catalog GET to the selected provider")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(catalog))}, nil
	})
	client := &agent.Client{APIKey: sdkKey, HTTPClient: &http.Client{Transport: tr}}
	e, err := pilot.Open(cfg, struct{ pilot.Forge }{}, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("model discovery started a job")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	pool, err := agent.NewKeyPool(nativeKey, []string{spareKey})
	if err != nil {
		t.Fatal(err)
	}
	e.SetProviderKeys(map[string]string{"native": nativeKey})
	e.SetProviderPools(map[string]*agent.KeyPool{"native": pool})
	h := Handler(e, fixtureRoot)
	accountHTTP(t, h, "", "models", "{}", 401)
	for _, role := range []string{"viewer", "operator", "approver"} {
		for _, scope := range [][]string{nil, {cfg.Repos[0].Name}} {
			key, _, err := e.MintForRepos(role, role, 1, scope)
			if err != nil {
				t.Fatal(err)
			}
			accountHTTP(t, h, key, "v1/models", "{}", 403)
		}
	}
	if requests != 0 {
		t.Fatal("unauthorized catalog request")
	}
	tag, _ := e.Changes()
	check := func(path, request, upstream string, models []string, limits map[string]int) {
		t.Helper()
		catalog = upstream
		before := requests
		raw := accountHTTP(t, h, fixtureRoot, path, request, 200)
		for _, hidden := range []string{sdkKey, nativeKey, spareKey, "private-field", "max_output_tokens"} {
			if strings.Contains(raw, hidden) {
				t.Fatal("returned hidden alias or upstream metadata")
			}
		}
		var got struct {
			Models []string       `json:"models"`
			Limits map[string]int `json:"output_limits"`
		}
		if requests != before+1 || json.Unmarshal([]byte(raw), &got) != nil || got.Models == nil ||
			!slices.Equal(got.Models, models) || !maps.Equal(got.Limits, limits) ||
			strings.Contains(raw, `"output_limits"`) != (len(limits) > 0) {
			t.Errorf("unexpected visible catalog or request count: %s (%d GETs)", raw, requests-before)
		}
	}
	endpoint, credential = cfg.Endpoint, sdkKey
	// Filter both the current credential and another provider's pool before
	// exposing limits. A raw top-level map is not a source of SDK limits.
	check("models", "{}", `{"data":[{"id":"beta"},{"id":"alpha","max_output_tokens":4096},
		{"id":"hide-fixture-gateway-token","max_output_tokens":1024},
		{"id":"hide-fixture-native-token","max_output_tokens":256},
		{"id":"hide-fixture-spare-token","max_output_tokens":512}],
		"output_limits":{"private-field":8192}}`, []string{"alpha", "beta"}, map[string]int{"alpha": 4096})
	check("v1/models", "{}", `{"data":[{"id":"beta","max_output_tokens":2048},{"id":"gamma"}]}`,
		[]string{"beta", "gamma"}, map[string]int{"beta": 2048})
	check("models", "{}", `{"data":[{"id":"beta"}]}`, []string{"beta"}, nil)
	check("models", "{}", `{"data":[{"id":"hide-fixture-spare-token","max_output_tokens":512}]}`, []string{}, nil)
	endpoint, credential = cfg.Providers[0].Endpoint, nativeKey
	check("v1/models", `{"provider":"native"}`, `{"data":[{"id":"alpha","max_output_tokens":4096}]}`, []string{"alpha"}, nil)
	if now, _ := e.Changes(); now != tag || e.Metrics().Spent != 0 {
		t.Fatal("model discovery changed durable state or charged a generation")
	}
}
