package pilot

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSpecialistRepositoriesShapeAndActivation(t *testing.T) {
	e, _ := liveHarness(t)
	rev := e.revision()
	reject := func(value string, historyAllowed bool) {
		t.Helper()
		raw := `{"specialists":[{"name":"Audit","stage":"review","enabled":false,"repositories":` + value + `}]}`
		if (checkStoredRoles(json.RawMessage(raw), 10) == nil) != historyAllowed || checkStoredRoles(json.RawMessage(raw), 9) == nil {
			t.Fatal("wrong dormant validation", value)
		}
		draft := `{"agents":` + raw + `}`
		if _, err := e.PreviewWorkflow(workflowInput(t, e, "", draft)); err == nil {
			t.Fatal("accepted invalid preview", value)
		}
		if e.UpdateSettings(policyPatch(t, e, draft)) == nil || e.revision() != rev {
			t.Fatal("invalid selection changed settings", value)
		}
	}
	for _, val := range []string{`null`, `[]`, `"demo/checkout"`, `{}`, `[null]`, `[42]`, `[""]`, `["*"]`, `["demo/"]`, `["demo/.."]`, `["demo/checkout/sub"]`, `["demo/checkout","Demo/Checkout"]`, `["demo/checkout","demo/checkout"]`} {
		reject(val, false)
	}
	for _, val := range []string{`["demo/retired"]`, `["Demo/Checkout"]`} {
		reject(val, true)
	}
	var list SpecialistRepositories
	for i := range 257 {
		list = append(list, fmt.Sprintf("owner/project-%d", i))
	}
	if !list[:256].valid() || list.valid() || (SpecialistRepositories{}).valid() {
		t.Fatal("invalid selection size")
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	reject(string(encoded), false)
	for _, form := range []string{`{"settings":{"values":%s}}`, `{"settings":{"history":[{"values":%s}]}}`} {
		for _, bad := range []string{
			`{"agents":{"main":{"repositories":["a/b"]}}}`,
			`{"agents":{"planner":{"Repositories":["a/b"]}}}`,
			`{"agents":{"specialists":[{"fallback":{"repositories":["a/b"]}}]}}`,
			`{"agents":{"specialists":[{"Repositories":["a/b"]}]}}`,
			`{"model_routes":[{"reviewer":{"repositories":["a/b"]}}]}`,
		} {
			if decodeStoredState([]byte(fmt.Sprintf(form, bad)), new(State)) {
				t.Fatal("misplaced restriction accepted", bad)
			}
		}
	}
}

func TestSpecialistRepositoriesCoverageAndTemplates(t *testing.T) {
	e, _ := liveHarness(t)
	const role = `{"name":"Analysis","stage":"plan","enabled":true,"repositories":["demo/checkout"]}`
	for _, child := range []string{
		`{"name":"QA","enabled":true,"stage":"plan","parallel":true,"depends_on":["Analysis"]}`,
		`{"name":"QA","enabled":true,"stage":"review","advice_from":["Analysis"]}`,
	} {
		for _, scope := range []string{"", `,"repositories":["demo/other"]`, `,"repositories":["demo/checkout","demo/other"]`, `,"repositories":["demo/checkout"]`} {
			raw := `{"specialists":[` + role + "," + strings.TrimSuffix(child, "}") + scope + `}]}`
			want := scope == `,"repositories":["demo/checkout"]`
			if (checkStoredRoles(json.RawMessage(raw), 10) == nil) != want {
				t.Fatal("invalid coverage", raw)
			}
		}
	}
	for _, scope := range []TemplateScope{"", "source"} {
		req := workflowInput(t, e, "bugfix", `{}`)
		req.TemplateScope = scope
		preview, err := e.PreviewWorkflow(req)
		if err != nil {
			t.Fatal(err)
		}
		preview.Agents.Specialists[0].Repositories = SpecialistRepositories{req.Repo}
		req.Values["agents"] = teamJSON(t, preview.Agents)
		if _, err = e.PreviewWorkflow(req); err == nil || !strings.Contains(err.Error(), "仓库") {
			t.Fatal("reused a restricted template role", err)
		}
	}
}

func TestSpecialistRepositoriesPersistAndRollback(t *testing.T) {
	e := offline(t)
	const draft = `{"agents":{"specialists":[{"name":"Audit","stage":"review","enabled":true,"repositories":["demo/checkout"]}]}}`
	applyPolicy(t, e, draft)
	original := e.revision()
	applyPolicy(t, e, strings.Replace(draft, `,"repositories":["demo/checkout"]`, "", 1))
	if e.revision() == original || e.cfg.team().Specialists[0].Repositories != nil {
		t.Fatal("explicit all and unrestricted scopes conflated")
	}
	cfg := e.defaults
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if err := x.UpdateSettings(SettingsPatch{Revision: x.revision(), Rollback: original}); err != nil {
		t.Fatal(err)
	}
	a := x.cfg.team().Specialists[0]
	if !slices.Equal(a.Repositories, []string{"demo/checkout"}) || a.applies("demo/new", "goal", false) || !a.applies("demo/checkout", "legacy", true) {
		t.Fatal("role widened after rollback")
	}
}

func TestSpecialistRepositoriesProviderSummary(t *testing.T) {
	e, _ := liveHarness(t)
	cfg := e.cfg
	cfg.Team = &AgentTeam{Specialists: []Specialist{{Name: "Audit", Stage: "review", OptionalAgent: OptionalAgent{Enabled: true}}}}
	key := func(repos SpecialistRepositories) string {
		t.Helper()
		cfg.Team.Specialists[0].Repositories = repos
		rows := e.configuredProviders(cfg)
		requirePrivateOverview(t, rows, "demo/retired", digest(repos))
		for _, row := range rows {
			for _, b := range row.Bindings {
				if b.Name == "Audit" {
					if b.RepoScoped != (repos != nil) {
						t.Fatal("missing scope hint")
					}
					return b.matchKey()
				}
			}
		}
		t.Fatal("missing specialist")
		return ""
	}
	if key(nil) == key(SpecialistRepositories{"demo/checkout"}) || key(SpecialistRepositories{"demo/retired"}) == key(SpecialistRepositories{"demo/checkout"}) {
		t.Fatal("provider status was reused after scope changes")
	}
}
