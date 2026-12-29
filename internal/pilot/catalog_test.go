package pilot

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestCatalogUsesOnlyDeployedCredentials(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{"vendor", "https://catalog.invalid/v1", false, ""}, {"public", "https://public.invalid/v1", true, ""}}
	e.SetProviderKeys(map[string]string{"vendor": "catalog-test-secret", "public": "unused"})
	requests := 0
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		key, exists := map[string]string{"example.invalid": "Bearer default-test-key", "catalog.invalid": "Bearer catalog-test-secret", "public.invalid": ""}[r.URL.Host]
		if !exists || r.Header.Get("Authorization") != key || r.URL.Path != "/v1/models" || r.Method != "GET" {
			t.Fatal("unexpected destination or key")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"writer"},{"id":"critic"},{"id":"writer"},{"id":"\r\n"}]}`))}, nil
	})
	e.models = &agent.Client{BaseURL: e.cfg.Endpoint, APIKey: "default-test-key", HTTPClient: &http.Client{Transport: tr}}
	for _, id := range []string{"", "public", "vendor"} {
		names, err := e.ModelCatalog(t.Context(), id)
		if err != nil || !slices.Equal(names, []string{"critic", "writer"}) {
			t.Fatalf("catalog %s %v %v", id, names, err)
		}
	}
	if _, err := e.ModelCatalog(t.Context(), "https://other.invalid"); err == nil || requests != 3 {
		t.Fatal("request outside provider allowlist")
	}
	applyPolicy(t, e, `{"agents":{"main":{"model":"writer"},"planner":{"enabled":true,"model":"critic","provider":"vendor"},"reviewer":{"provider":"vendor","model":"critic"},"specialists":[{"enabled":true,"name":"Read","provider":"public","model":"writer","stage":"plan"}]}}`)
	checks, err := e.Diagnose(t.Context())
	if err != nil || requests != 6 {
		t.Fatal("expected one query per active provider", requests, err)
	}
	out, _ := json.Marshal([]any{checks, e.Settings(true)})
	if strings.Contains(string(out), "test-key") || strings.Contains(string(out), "test-secret") || !strings.Contains(string(out), "目录已确认 规划、审查") {
		t.Fatal("unexpected diagnostics")
	}
}

func TestProviderValidationAndReadOnlySettings(t *testing.T) {
	e, _ := liveHarness(t)
	for _, items := range [][]Provider{
		{{"default", "https://models.invalid", false, ""}}, {{"invalid.name", "https://models.invalid", false, ""}},
		{{"dup", "https://a.invalid", false, ""}, {"dup", "https://b.invalid", false, ""}},
		{{"name", "http://notlocal.invalid", false, ""}}, {{"name", "https://secret@models.invalid/", false, ""}},
		{{"name", "https://models.invalid/v1?token=secret", false, ""}},
	} {
		c := e.cfg
		c.Providers = items
		if c.Validate() == nil {
			t.Fatal("accepted invalid provider")
		}
	}
	for _, patch := range []string{`{"model_providers":[]}`, `{"sandbox":{"memory_mib":512}}`, `{"agents":{"main":{"api_key":"secret"}}}`, `{"workflow":{"unknown_key":true}}`} {
		if e.UpdateSettings(policyPatch(t, e, patch)) == nil {
			t.Fatal("accepted invalid override", patch)
		}
	}
}
