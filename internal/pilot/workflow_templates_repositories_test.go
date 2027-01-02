package pilot

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func workflowRepoHarness(t *testing.T, otherLimit float64) *Engine {
	t.Helper()
	fixture, f := liveHarness(t)
	cfg := fixture.defaults
	cfg.Data, cfg.Approval = t.TempDir(), true
	other := cfg.Repos[0]
	other.Name, other.DailyUSD = "demo/inventory", otherLimit
	cfg.Repos = append(cfg.Repos, other)
	e, err := Open(cfg, f, f, fixture.test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestWorkflowTemplateRepositoryCatalog(t *testing.T) {
	e := workflowRepoHarness(t, 0)
	applyPolicy(t, e, `{"agents":{"main":{"prompt":"keep"},"reviewer":{"prompt":"check"},
		"repair":{"enabled":true,"prompt":"fix"},"specialists":[
			{"name":"Other","enabled":true,"stage":"review","repositories":["demo/inventory"],"advice_from":[]}
		]}}`)
	before, revision := digest(e.db), e.revision()
	templates, sources := WorkflowTemplates()
	for _, scope := range []TemplateScope{"repo", "repo_source"} {
		for _, recipe := range templates {
			t.Run(string(scope)+"/"+recipe.ID, func(t *testing.T) {
				for _, source := range sources {
					req := workflowInput(t, e, recipe.ID, `{}`)
					req.TemplateScope, req.Source = scope, source
					p, err := e.PreviewWorkflow(req)
					if err != nil {
						t.Fatal(source, err)
					}
					stages := []string{"plan", "review"}
					if recipe.ID == "release" {
						stages = stages[1:]
					}
					if p.TemplateScope != scope || p.Template != recipe.ID || p.Repo != req.Repo || p.Source != source ||
						p.Revision != revision || !p.Approval || len(p.Changes) != len(stages) || len(p.Agents.Specialists) != 1+len(stages) {
						t.Fatal("wrong repository scope or changes", source, p.Changes)
					}
					warnings := strings.Join(p.Warnings, " ")
					if !strings.Contains(warnings, "所选仓库") || strings.Contains(warnings, "所有仓库") ||
						strings.Contains(warnings, "所有任务来源") != (scope == "repo") {
						t.Fatal("wrong repository scope warning", source, warnings)
					}
					unchanged := p.Agents
					unchanged.Specialists = unchanged.Specialists[:1]
					if !reflect.DeepEqual(unchanged, e.cfg.team()) {
						t.Fatal("fixed roles or existing scoped specialist changed")
					}
					var selected SpecialistSources
					if scope == "repo_source" {
						selected = SpecialistSources{source}
					}
					for i, s := range p.Agents.Specialists[1:] {
						if !s.Enabled || s.When != "" || s.Parallel != (recipe.ID == "release") || s.Stage != stages[i] ||
							!slices.Equal(s.Repositories, []string{req.Repo}) || !reflect.DeepEqual(s.Sources, selected) ||
							!strings.Contains(s.Prompt, "[ForgePilot/"+recipe.ID+"/"+stages[i]+"]") {
							t.Fatal("unexpected template role", source, s)
						}
					}
					req.Values["agents"] = teamJSON(t, p.Agents)
					repeat, err := e.PreviewWorkflow(req)
					if err != nil || len(repeat.Changes) != 0 || !reflect.DeepEqual(repeat.Agents, p.Agents) {
						t.Fatal("non-idempotent repository template", source, err)
					}
				}
			})
		}
	}
	if digest(e.db) != before || e.revision() != revision || e.reserved != 0 {
		t.Fatal("template preview changed stored settings or ledger")
	}
}

func TestWorkflowTemplateRepositoryReuse(t *testing.T) {
	e := workflowRepoHarness(t, 0)
	req := workflowInput(t, e, "dependencies", `{}`)
	req.TemplateScope = "repo_source"
	preview, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	team := preview.Agents
	role := &team.Specialists[0]
	role.Name, role.Enabled, role.Model = "custom plan", false, "custom-model"
	role.Prompt += "\nPreserve my instructions."
	role.AdviceFrom = AdviceSources{}
	req.Values["agents"] = teamJSON(t, team)
	again, err := e.PreviewWorkflow(req)
	role.Enabled = true
	if err != nil || len(again.Changes) != 1 || !reflect.DeepEqual(again.Agents, team) {
		t.Fatal("did not preserve and re-enable exactly the selected role", err)
	}
	for _, change := range []func(*WorkflowPreviewRequest){
		func(r *WorkflowPreviewRequest) { r.TemplateScope = "" },
		func(r *WorkflowPreviewRequest) { r.TemplateScope = "source" },
		func(r *WorkflowPreviewRequest) { r.TemplateScope = "repo" },
		func(r *WorkflowPreviewRequest) { r.Repo = "demo/inventory" },
		func(r *WorkflowPreviewRequest) { r.Source = "manual" },
	} {
		conflict := req
		change(&conflict)
		if _, err := e.PreviewWorkflow(conflict); err == nil || !strings.Contains(err.Error(), "仓库") {
			t.Fatal("silently moved a marked role to another scope", conflict.TemplateScope, err)
		}
	}
	role.Repositories = append(role.Repositories, "demo/inventory")
	req.Values["agents"] = teamJSON(t, team)
	if _, err := e.PreviewWorkflow(req); err == nil {
		t.Fatal("narrowed a multi-repository role")
	}
	// The six specialist slots are shared, even by disjoint repositories.
	other := AgentTeam{}
	for _, name := range []string{"one", "two", "three", "four", "five"} {
		other.Specialists = append(other.Specialists, Specialist{
			Name: name, Stage: "review", Repositories: SpecialistRepositories{"demo/inventory"},
		})
	}
	req.Values["agents"] = teamJSON(t, other)
	if _, err := e.PreviewWorkflow(req); err == nil || !strings.Contains(err.Error(), "6") {
		t.Fatal("repository template exceeded the shared specialist limit", err)
	}
	req.Template = "release"
	if p, err := e.PreviewWorkflow(req); err != nil || len(p.Agents.Specialists) != 6 {
		t.Fatal("single reviewer should fit the final slot", err)
	}
}

func TestWorkflowTemplateRepositoryDispatch(t *testing.T) {
	// The second repository can afford the default workflow ($0.129728),
	// but not the independent release review ($0.199456 with the writer).
	e := workflowRepoHarness(t, .14)
	req := workflowInput(t, e, "release", `{}`)
	for _, scope := range []TemplateScope{"", "source", "repo", "repo_source"} {
		bad := req
		bad.TemplateScope = scope
		if scope == "repo" || scope == "repo_source" {
			bad.Repo = "demo/inventory"
		}
		if _, err := e.PreviewWorkflow(bad); err == nil || !strings.Contains(err.Error(), "demo/inventory") {
			t.Fatal("ignored the affected repository's cap", scope, err)
		}
	}
	for _, scope := range []TemplateScope{"repo", "repo_source"} {
		t.Run(string(scope), func(t *testing.T) {
			candidate := req
			candidate.TemplateScope = scope
			p, err := e.PreviewWorkflow(candidate)
			if err != nil {
				t.Fatal(err)
			}
			checkCallSpend(t, .199456, p.First.Reserved, p.Repair.Reserved)
			checkCallSpend(t, .139456, p.ReviewFirst.Reserved, p.ReviewRepair.Reserved)
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			if _, err = x.ApplySettings(SettingsPatch{Revision: p.Revision, Values: fields{"agents": teamJSON(t, p.Agents)}}); err != nil {
				t.Fatal(err)
			}
			raw := callSnapshot(t, x)
			for _, tc := range []struct {
				repo, source string
				active       bool
			}{
				{req.Repo, "issue", true},
				{req.Repo, "manual", scope == "repo"},
				{"demo/inventory", "issue", false},
			} {
				taskEngine, f := bootCallSnapshot(t, x, raw)
				if tc.source == "issue" {
					if n, err := taskEngine.ScanRepository(t.Context(), tc.source, tc.repo); err != nil || n != 1 {
						t.Fatal(n, err)
					}
				} else if err := taskEngine.Create(tc.repo, "Release verification", ""); err != nil {
					t.Fatal(err)
				}
				draft := workflowInput(t, taskEngine, "", `{}`)
				draft.Repo, draft.Source = tc.repo, tc.source
				current := checkWorkflowSlots(t, taskEngine, draft, [4]string{})
				job := taskEngine.db.Tasks[0]
				want, review, slot, reviewers := .129728, .069728, 0.0, 1
				if tc.active {
					want, review, slot, reviewers = .199456, .139456, .00005, 2
				}
				checkCallSpend(t, want, current.First.Reserved, current.Repair.Reserved, routeSnapshot(t, taskEngine, job.ID).AttemptUSD)
				checkCallSpend(t, review, current.ReviewFirst.Reserved, current.ReviewRepair.Reserved)
				if len(current.First.Waves) != 2 || len(current.First.Waves[1].Roles) != reviewers {
					t.Fatal(tc, "wrong review wave", current.First.Waves)
				}
				if !taskEngine.step(t.Context()) || job.Status != "awaiting_approval" || len(f.publications) != 0 ||
					len(job.Calls) != reviewers+1 ||
					slices.ContainsFunc(job.Calls, func(c CallRecord) bool { return c.Name == p.Agents.Specialists[0].Name }) != tc.active {
					t.Fatal(tc, job.Status, job.Error, job.Calls)
				}
				checkCallSpend(t, .00015+slot, job.Cost, taskEngine.db.Spent, taskEngine.db.RepoSpend[tc.repo])
				checkCallSpend(t, slot, taskEngine.db.RoleSpend["specialist:1"])
			}
		})
	}
}
