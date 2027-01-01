package pilot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestProviderBindingConditions(t *testing.T) {
	e := providerEngine(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("reading bindings contacted a provider")
		return nil, nil
	})
	e.cfg.Providers = []Provider{{ID: "other", Endpoint: "https://other.invalid", Anonymous: true}}
	applyPolicy(t, e, `{
		"agents":{
			"main":{"model":"writer","fallback":{"model":"spare"}},
			"reviewer":{"model":"judge","fallback":{"model":"second"}},
			"planner":{"enabled":true,"model":"brain","fallback":{"model":"rescue"}},
			"repair":{"enabled":true,"model":"fix","fallback":{"model":"patch"}},
			"specialists":[
				{"name":"Audit","stage":"review","enabled":true,"model":"audit","when":"repair",
				 "sources":["ci","issue"],"fallback":{"provider":"other","model":"verify"}},
				{"name":"Design","stage":"plan","enabled":true,"when":"first","sources":["manual"]},
				{"name":"Disabled","stage":"plan","enabled":false,"sources":["fixme"]}
			]
		},
		"model_routes":[
			{"repo":"demo/checkout","source":"issue","complexity":"complex",
			 "main":{"provider":"other","model":"write-issue"},"reviewer":{"model":"judge-issue"}},
			{"complexity":"simple","main":{"model":"small"}}
		]
	}`)
	before := digest(e.cfg)
	view := e.ProviderOverview()
	requirePrivateOverview(t, view, digest("demo/checkout"), "Disabled", "fixme",
		`"repo_scoped":false`, `"sources":null`, `"sources":[]`, `"complexity":""`, `"when":""`)
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"when":"first"`, `"when":"repair"`, `"sources":["ci","issue"]`,
		`"sources":["issue"]`, `"complexity":"complex"`, `"repo_scoped":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing API condition %s", want)
		}
	}
	var total, backups, goals int
	for _, p := range view.Providers {
		for _, b := range p.Bindings {
			total++
			if b.Fallback {
				backups++
			}
			var when, complexity string
			var sources []string
			switch b.Name {
			case "主 Agent":
				when = "first"
			case "返修":
				when = "repair"
			case "Audit":
				when, sources = "repair", []string{"ci", "issue"}
				if b.Fallback != (p.ID == "other") {
					t.Fatal("specialist fallback provider changed")
				}
			case "Design":
				when, sources = "first", []string{"manual"}
			case "规划":
				if b.Stage == "goal" {
					goals++
					if b.Fallback || b.Model != "brain" {
						t.Fatal("goal planning must use the primary model")
					}
				}
			case "审查":
			default:
				t.Fatalf("unexpected role %q", b.Name)
			}
			switch b.Route {
			case 1:
				complexity, sources = "complex", []string{"issue"}
			case 2:
				complexity = "simple"
			}
			if b.When != when || !slices.Equal(b.Sources, sources) || b.Complexity != complexity || b.RepoScoped != (b.Route == 1) {
				t.Fatalf("wrong conditions for %s, route %d, fallback %t", b.Name, b.Route, b.Fallback)
			}
			if len(b.Sources) > 0 {
				// Each binding, even another role on this same route, must own its slice.
				b.Sources[0] = "changed"
			}
		}
	}
	if total != 18 || backups != 8 || goals != 1 || digest(e.cfg) != before {
		t.Fatalf("missing or aliased bindings: %d total, %d backups, %d goals", total, backups, goals)
	}
}

func TestProviderCatalogInvalidatesChangedConditions(t *testing.T) {
	var requests int
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Fatal("unexpected provider request")
		}
		return catalogResponse(200, `{"data":[{"id":"writer"},{"id":"audit"},{"id":"scoped"}]}`), nil
	})
	other := e.cfg.Repos[0]
	other.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, other)
	applyPolicy(t, e, `{
		"agents":{
			"main":{"model":"writer"},"reviewer":{"model":"judge"},
			"repair":{"enabled":true,"model":"fix"},
			"specialists":[
				{"name":"Audit","stage":"review","enabled":true,"model":"audit","sources":["ci"]},
				{"name":"Design","stage":"plan","enabled":true,"model":"design","when":"first"}
			]
		},
		"model_routes":[
			{"repo":"demo/checkout","reviewer":{"model":"scoped"}},
			{"source":"manual","reviewer":{"model":"by-source"}},
			{"complexity":"simple","reviewer":{"model":"by-size"}},
			{"source":"issue","main":{"model":"by-round"}}
		]
	}`)
	checked, err := e.CheckProvider(t.Context(), "default")
	if err != nil || len(checked.Bindings) != 9 {
		t.Fatalf("initial catalog check: %v", err)
	}
	requirePrivateOverview(t, checked, digest("demo/checkout"))
	for _, b := range checked.Bindings {
		if b.Matched == nil || *b.Matched != (b.Model == "writer" || b.Model == "audit" || b.Model == "scoped") {
			t.Fatalf("missing initial evidence for %s", b.Model)
		}
	}
	// Keep every model and route number unchanged. Each changed binding
	// differs in just one condition, including a scoped-to-scoped repo edit.
	applyPolicy(t, e, `{
		"agents":{
			"main":{"model":"writer"},"reviewer":{"model":"judge"},
			"specialists":[
				{"name":"Audit","stage":"review","enabled":true,"model":"audit","sources":["issue"]},
				{"name":"Design","stage":"plan","enabled":true,"model":"design","when":"repair"}
			]
		},
		"model_routes":[
			{"repo":"demo/other","reviewer":{"model":"scoped"}},
			{"source":"goal","reviewer":{"model":"by-source"}},
			{"complexity":"complex","reviewer":{"model":"by-size"}},
			{"source":"issue","main":{"model":"by-round"}}
		]
	}`)
	fresh := e.ProviderOverview().Providers[0]
	requirePrivateOverview(t, fresh, "demo/other", digest("demo/other"))
	if requests != 1 || len(fresh.Bindings) != 8 {
		t.Fatal("unexpected recheck or retained repair binding")
	}
	for _, b := range fresh.Bindings {
		if b.Model == "judge" {
			if b.Matched == nil || *b.Matched {
				t.Fatal("lost evidence for unchanged reviewer")
			}
		} else if b.Matched != nil {
			t.Fatalf("stale catalog result for %s", b.Model)
		}
		if b.Stage == "code" {
			requirePrivateOverview(t, b, `"when"`)
		}
	}
}
