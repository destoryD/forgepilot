package pilot

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestSpecialistSourcesValidation(t *testing.T) {
	e, _ := liveHarness(t)
	for _, invalid := range []string{`null`, `[]`, `"ci"`, `{}`, `[null]`, `[""]`, `["Issue"]`, `["ci","ci"]`, `["ci",1]`, `["ci","other"]`} {
		team := `{"specialists":[{"name":"Off","stage":"review","enabled":false,"sources":` + invalid + `}]}`
		if checkStoredRoles(json.RawMessage(team), 10) == nil {
			t.Fatal("invalid historical condition accepted", invalid)
		}
		if _, err := e.PreviewWorkflow(workflowInput(t, e, "", `{"agents":`+team+`}`)); err == nil {
			t.Fatal("invalid draft condition accepted", invalid)
		}
	}
	if _, err := e.PreviewWorkflow(workflowInput(t, e, "", `{"agents":{"main":{"sources":["ci"]}}}`)); err == nil {
		t.Fatal("writer must always run")
	}
	legacy := Specialist{Name: "Audit", Stage: "review"}
	if !legacy.applies("", "", false) || !legacy.applies("", "unknown", true) || !legacy.Sources.covers(modelSources) {
		t.Fatal("legacy role narrowed")
	}
	team := AgentTeam{Specialists: []Specialist{legacy}}
	if checkStoredRoles(teamJSON(t, team), 9) != nil {
		t.Fatal("legacy role rejected")
	}
	team.Specialists[0].Sources = slices.Clone(modelSources)
	role := team.Specialists[0]
	if role.applies("", "unknown", true) || role.Sources.covers(nil) || !role.applies("", "goal", true) {
		t.Fatal("explicit selection must be preserved")
	}
	raw := teamJSON(t, team)
	if checkStoredRoles(raw, 9) == nil || checkStoredRoles(raw, 10) != nil {
		t.Fatal("new condition accepted under wrong schema")
	}
	team.Specialists[0].Sources = SpecialistSources{}
	if validateOrchestration(team) == nil {
		t.Fatal("empty selection accepted")
	}
}

func TestSpecialistSourcesDependenciesAndTemplates(t *testing.T) {
	e, _ := liveHarness(t)
	req := workflowInput(t, e, "", `{"agents":{"specialists":[
		{"name":"A","stage":"plan","enabled":true,"sources":["issue","goal"]},
		{"name":"B","stage":"plan","enabled":true,"when":"first","parallel":true,"depends_on":["A"],"sources":["issue"]}
	]}}`)
	for source, expected := range map[string]int{"issue": 4, "goal": 3, "manual": 2} {
		req.Source = source
		p, err := e.PreviewWorkflow(req)
		if err != nil || len(p.First.Waves) != expected || len(p.Repair.Waves) != min(3, expected) {
			t.Fatal(source, err, p.First.Waves, p.Repair.Waves)
		}
		for _, sources := range []SpecialistSources{nil, {"issue", "manual"}} {
			p.Agents.Specialists[1].Sources = sources
			bad := req
			bad.Values = fields{"agents": teamJSON(t, p.Agents)}
			if _, err = e.PreviewWorkflow(bad); err == nil || checkStoredRoles(bad.Values["agents"], 10) == nil {
				t.Fatal("dependency can disappear", sources)
			}
		}
	}
	req = workflowInput(t, e, "bugfix", `{}`)
	p, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	p.Agents.Specialists[0].Sources = SpecialistSources{"issue"}
	req.Values["agents"] = teamJSON(t, p.Agents)
	if _, err = e.PreviewWorkflow(req); err == nil {
		t.Fatal("reapplying a template silently changed a source restriction")
	}
}

func TestSpecialistSourcesSharedRoute(t *testing.T) {
	e, _ := liveHarness(t)
	req := workflowInput(t, e, "", `{
		"daily_usd":0.205,
		"agents":{"specialists":[
			{"name":"Audit","stage":"review","enabled":true,"sources":["issue"],"daily_usd":0.1},
			{"name":"Check","stage":"review","enabled":true,"sources":["goal"]}
		]},
		"model_routes":[{"repo":"demo/checkout","max_attempt_usd":0.205,
			"reviewer":{"model":"judge","input_per_million_usd":2}}]
	}`)
	e.db.Day = now().Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = .06, map[string]float64{"specialist:1": .06}
	const slot = "specialist:1"
	issue := checkWorkflowSlots(t, e, req, [4]string{slot, slot, slot, slot})
	if issue.First.Route != 0 || issue.First.MatchedRoute != 1 || issue.First.Blocked || issue.ReviewFirst.Route != 0 || issue.ReviewFirst.Blocked {
		t.Fatal("issue should fall back to the default model", issue.First, issue.ReviewFirst)
	}
	checkCallSpend(t, .199456, issue.First.Reserved, issue.Repair.Reserved)
	checkCallSpend(t, .139456, issue.ReviewFirst.Reserved, issue.ReviewRepair.Reserved)
	req.Source = "manual"
	manual := checkWorkflowSlots(t, e, req, [4]string{})
	if manual.First.Route != 1 || manual.ReviewRepair.Route != 1 || manual.First.Blocked {
		t.Fatal("unrelated role affected the shared route", manual.First)
	}
	checkCallSpend(t, .19792, manual.First.Reserved, manual.Repair.Reserved)
	cfg, err := overlay(e.cfg, req.Values)
	if err != nil {
		t.Fatal(err)
	}
	prices := cfg.routeEstimates()
	checkCallSpend(t, .199456, prices.forRepo(req.Repo))
	for _, source := range []string{"manual", "issue", "goal", "legacy"} {
		want := manual.First
		if source == "issue" || source == "goal" {
			want = issue.First
		}
		got := prices.selectRoute(req.Repo, source, "simple", false)
		if got.Route != want.Route || got.AttemptUSD != want.Reserved {
			t.Fatal(source, got, want)
		}
	}
}
