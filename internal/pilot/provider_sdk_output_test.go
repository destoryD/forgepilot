package pilot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// An unknown limit or match must be absent, not a zero or null in the API.
func checkSDKOutputBinding(t *testing.T, b ProviderBinding, request, limit int, match string) {
	t.Helper()
	raw, err := json.Marshal(b)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &fields) != nil {
		t.Fatal("invalid binding JSON", err)
	}
	number := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	if b.RequestedOutputTokens != request || b.MaxOutputTokens != limit ||
		string(fields["requested_output_tokens"]) != number(request) || string(fields["max_output_tokens"]) != number(limit) ||
		string(fields["matched"]) != match {
		t.Fatalf("want request=%d limit=%d match=%q, got %s", request, limit, match, raw)
	}
}

func TestProviderSDKOutputPlanning(t *testing.T) {
	brain := "brain@" + strings.Repeat("a", 64)
	requests := 0
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Body != nil {
			t.Fatal("unexpected generation")
		}
		return catalogResponse(200, fmt.Sprintf(`{"data":[{"id":"writer","max_output_tokens":8192},
			{"id":%q,"max_output_tokens":3072},{"id":"rescue"},{"id":"brain","max_output_tokens":12345},
			{"id":"unused-alias","max_output_tokens":54321}]}`, brain)), nil
	})
	e.cfg.Protocol = agent.ProtocolAgentSDK
	configure := func(max int) {
		t.Helper()
		applyPolicy(t, e, fmt.Sprintf(`{"agents":{"main":{"model":"writer"},"reviewer":{"model":"critic"},
			"planner":{"enabled":true,"model":%q,"max_tokens":%d,"fallback":{"model":"rescue"}}}}`, brain, max))
	}
	configure(0)
	before := e.ProviderOverview().Providers[0]
	if requests != 0 || len(before.Bindings) != 5 {
		t.Fatal("expected offline bindings and no goal fallback")
	}
	for i, n := range []int{8192, 2048, 2048, 1536, 4096} {
		checkSDKOutputBinding(t, before.Bindings[i], n, 0, "")
	}
	got, err := e.CheckProvider(t.Context(), "default")
	if err != nil || got.LastCheck == nil || got.LastCheck.Status != "ok" || got.LastCheck.ModelCount != 5 {
		t.Fatal("catalog check", err)
	}
	for _, p := range []ProviderSummary{got, e.ProviderOverview().Providers[0]} {
		requirePrivateOverview(t, p, "unused-alias", ":54321", ":12345")
		b := p.Bindings
		if len(b) != 5 || b[1].Stage != "plan" || b[1].Model != brain || !b[2].Fallback || b[2].Model != "rescue" ||
			b[4].Stage != "goal" || b[4].Fallback || b[4].Model != brain {
			t.Fatal("wrong task or goal bindings")
		}
		checkSDKOutputBinding(t, b[0], 8192, 8192, "true")
		checkSDKOutputBinding(t, b[1], 2048, 3072, "true")
		checkSDKOutputBinding(t, b[2], 2048, 0, "true")
		checkSDKOutputBinding(t, b[3], 1536, 0, "false")
		checkSDKOutputBinding(t, b[4], 4096, 3072, "true")
	}
	// Only a changed effective request invalidates a binding. Raising the
	// task limit above 4096 does not raise the standalone planning cap.
	configure(6000)
	b := e.ProviderOverview().Providers[0].Bindings
	checkSDKOutputBinding(t, b[1], 6000, 0, "")
	checkSDKOutputBinding(t, b[2], 6000, 0, "")
	checkSDKOutputBinding(t, b[4], 4096, 3072, "true")
	configure(1024)
	b = e.ProviderOverview().Providers[0].Bindings
	checkSDKOutputBinding(t, b[0], 8192, 8192, "true")
	checkSDKOutputBinding(t, b[1], 1024, 0, "")
	checkSDKOutputBinding(t, b[2], 1024, 0, "")
	checkSDKOutputBinding(t, b[4], 1024, 0, "")
	if requests != 1 {
		t.Fatal("settings update or overview contacted provider")
	}
}

func TestProviderSDKOutputScope(t *testing.T) {
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Body != nil {
			t.Fatal("unexpected generation")
		}
		return catalogResponse(200, `{"data":[{"id":"backup","max_output_tokens":512},
			{"id":"writer-private-first","max_output_tokens":12345},{"id":"native","max_output_tokens":4096}]}`), nil
	})
	e.cfg.Protocol = agent.ProtocolAgentSDK
	e.cfg.Providers = []Provider{{ID: "other", Protocol: "openai", Endpoint: "https://other.invalid/v1", Anonymous: true}}
	// As in the existing privacy fixture, simulate a deployment whose
	// configured alias accidentally contains a runtime credential.
	e.cfg.Team = &AgentTeam{
		Main:     agent.Profile{Model: "writer-private-first", MaxTokens: 1853},
		Reviewer: agent.Profile{Provider: "other", Model: "native", MaxTokens: 777, Fallback: &agent.Fallback{Model: "backup"}},
	}
	sdk, err := e.CheckProvider(t.Context(), "default")
	if err != nil || len(sdk.Bindings) != 2 || sdk.Bindings[0].Model != hiddenProviderLabel || !sdk.Bindings[1].Fallback {
		t.Fatal("invalid SDK identity or fallback", err)
	}
	requirePrivateOverview(t, sdk, ":12345", ":1853", ":4096")
	checkSDKOutputBinding(t, sdk.Bindings[0], 0, 0, "")
	checkSDKOutputBinding(t, sdk.Bindings[1], 777, 512, "true")
	native, err := e.CheckProvider(t.Context(), "other")
	if err != nil || len(native.Bindings) != 1 {
		t.Fatal("missing native binding", err)
	}
	checkSDKOutputBinding(t, native.Bindings[0], 0, 0, "true")
}

func TestProviderSDKOutputLimitedRefresh(t *testing.T) {
	// The adapter sorts IDs lexicographically before applying the view cap.
	var items []string
	for i := 0; i <= providerCatalogLimit; i++ {
		items = append(items, fmt.Sprintf(`{"id":"alias-%04d","max_output_tokens":%d}`, i, 1000+i))
	}
	second := false
	var e *Engine
	e = providerEngine(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Body != nil {
			t.Fatal("unexpected model request")
		}
		if second {
			p := e.ProviderOverview().Providers[0]
			if !p.Checking {
				t.Fatal("missing refresh status")
			}
			checkSDKOutputBinding(t, p.Bindings[0], 8192, 0, "")
			return catalogResponse(200, `{"data":[{"id":"alias-0000"}]}`), nil
		}
		return catalogResponse(200, `{"data":[`+strings.Join(items, ",")+`]}`), nil
	})
	e.cfg.Protocol = agent.ProtocolAgentSDK
	e.cfg.Model, e.cfg.Reviewer = "alias-0000", fmt.Sprintf("alias-%04d", providerCatalogLimit)
	p, err := e.CheckProvider(t.Context(), "default")
	if err != nil || p.LastCheck == nil || !p.LastCheck.Limited || p.LastCheck.ModelCount != providerCatalogLimit {
		t.Fatal("missing partial catalog", err)
	}
	checkSDKOutputBinding(t, p.Bindings[0], 8192, 1000, "true")
	// The wire decoder saw this ID and limit, but the view did not.
	checkSDKOutputBinding(t, p.Bindings[1], 1536, 0, "")
	prior := e.providerChecks["default"]
	prior.until = time.Time{}
	e.providerChecks["default"] = prior
	second = true
	p, err = e.CheckProvider(t.Context(), "default")
	if err != nil || p.LastCheck == nil || p.LastCheck.Limited || p.Checking {
		t.Fatal("bad refresh", err)
	}
	checkSDKOutputBinding(t, p.Bindings[0], 8192, 0, "true")
	checkSDKOutputBinding(t, p.Bindings[1], 1536, 0, "false")
}

func TestProviderSDKOutputReturningKey(t *testing.T) {
	var requests int
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != "GET" || r.Body != nil {
			t.Fatal("unexpected generation")
		}
		switch requests {
		case 2, 4:
			return catalogResponse(401, ""), nil
		case 6:
			return catalogResponse(503, "upstream-body"), nil
		}
		return catalogResponse(200, `{"data":[{"id":"writer","max_output_tokens":4096}]}`), nil
	})
	e.cfg.Protocol, e.cfg.Model, e.cfg.Reviewer = agent.ProtocolAgentSDK, "writer", "reviewer"
	e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, "private-first", "private-next")})
	p, err := e.CheckProvider(t.Context(), "default")
	if err != nil || len(p.Bindings) != 2 {
		t.Fatal(err)
	}
	checkSDKOutputBinding(t, p.Bindings[0], 8192, 4096, "true")
	// An independent directory reader moves the preferred key away and
	// back. Neither selection can inherit the original limit.
	for _, key := range []int{2, 1} {
		if _, err := e.ModelCatalog(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		p = e.ProviderOverview().Providers[0]
		if p.Keys.Preferred != key || p.LastCheck == nil || !p.LastCheck.Stale {
			t.Fatal("unexpected credential state")
		}
		checkSDKOutputBinding(t, p.Bindings[0], 8192, 0, "")
	}
	check := e.providerChecks["default"]
	check.until = time.Time{}
	e.providerChecks["default"] = check
	p, err = e.CheckProvider(t.Context(), "default")
	if err != nil || requests != 6 || p.LastCheck == nil || p.LastCheck.Status != "failed" {
		t.Fatal("expected a failed refresh", err)
	}
	checkSDKOutputBinding(t, p.Bindings[0], 8192, 0, "")
}
