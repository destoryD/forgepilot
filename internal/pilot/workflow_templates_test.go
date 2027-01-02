package pilot

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func workflowInput(t *testing.T, e *Engine, id, draft string) WorkflowPreviewRequest {
	t.Helper()
	p := policyPatch(t, e, draft)
	return WorkflowPreviewRequest{Revision: p.Revision, Template: id, Repo: "demo/checkout", Source: "issue", Values: p.Values}
}

func teamJSON(t *testing.T, team AgentTeam) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(team)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWorkflowTemplateCatalogAndIsolation(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{
		"require_approval":true,"workflow":{"test_timeout_seconds":37},
		"agents":{
			"main":{"prompt":"keep\n","model":"my-main","fallback":{"model":"safe"},"temperature":0},
			"reviewer":{"prompt":"custom reviewer","model":"judge"},
			"repair":{"enabled":true,"model":"patch","prompt":"custom repair"},
			"specialists":[{"name":"已有","stage":"review","enabled":true,"parallel":true,"depends_on":["审查"],"model":"qa"}]
		}
	}`)
	templates, sources := WorkflowTemplates()
	if len(templates) != 10 || !slices.Equal(sources, modelSources) {
		t.Fatal("incomplete catalog")
	}
	before, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	revision, state := e.revision(), digest(e.db)
	seen := map[string]bool{}
	for _, template := range templates {
		if seen[template.ID] || template.ID == "" || template.Name == "" || template.Description == "" {
			t.Fatal("invalid template", template)
		}
		seen[template.ID] = true
		t.Run(template.ID, func(t *testing.T) {
			req := workflowInput(t, e, template.ID, `{}`)
			p, err := e.PreviewWorkflow(req)
			if err != nil {
				t.Fatal(err)
			}
			a := p.Agents
			want := 3
			if template.ID == "release" {
				want = 2
			}
			if len(a.Specialists) != want || !reflect.DeepEqual(a.Specialists[0], e.cfg.Team.Specialists[0]) ||
				!strings.HasPrefix(a.Main.Prompt, "keep\n") || a.Main.Model != "my-main" || a.Main.Fallback.Model != "safe" ||
				a.Main.Temperature == nil || *a.Main.Temperature != 0 || a.Reviewer.Model != "judge" || a.Repair.Model != "patch" ||
				!strings.HasPrefix(a.Repair.Prompt, "custom repair\n") || !strings.HasPrefix(a.Reviewer.Prompt, "custom reviewer\n") ||
				!p.Approval || p.Test.Kind != "docker" || p.Test.Timeout != 37 || len(p.Changes) == 0 {
				t.Fatal("template removed or overwrote existing settings")
			}
			for _, s := range a.Specialists[1:] {
				if !s.Enabled || !strings.Contains(s.Prompt, "[ForgePilot/"+template.ID+"/") {
					t.Fatal("missing specialist instructions")
				}
			}
			req.Values["agents"] = teamJSON(t, a)
			again, err := e.PreviewWorkflow(req)
			if err != nil || len(again.Changes) != 0 || !reflect.DeepEqual(a, again.Agents) ||
				!reflect.DeepEqual(p.First, again.First) || !reflect.DeepEqual(p.Repair, again.Repair) {
				t.Fatal("non-idempotent recipe", err)
			}
			a.Main.Fallback.Model = "changed"
			a.Specialists[0].DependsOn[0] = "changed"
			if revision != e.revision() || state != digest(e.db) {
				t.Fatal("preview mutated configuration or state")
			}
		})
	}
	after, err := os.ReadFile(e.path)
	if err != nil || !bytes.Equal(before, after) || len(rec.requested)+len(rec.publications) > 0 || e.reserved != 0 {
		t.Fatal("preview persisted or dispatched work")
	}
}

func TestWorkflowTemplateSourceCatalog(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"agents":{
		"main":{"model":"base","prompt":"keep","temperature":0,"fallback":{"model":"safe"}},
		"planner":{"enabled":true,"model":"plan"},"repair":{"enabled":true,"prompt":"repair"},
		"reviewer":{"model":"critic","prompt":"independent"},
		"specialists":[{"name":"Custom QA","model":"qa","stage":"review","enabled":true,
			"parallel":true,"depends_on":["审查"],"advice_from":[],"when":"repair","sources":["goal","issue"]}]
	}}`)
	templates, sources := WorkflowTemplates()
	before := teamJSON(t, e.cfg.team())
	original := digest(e.db)
	// Compare all four dispatch paths. Switching the preview to a different
	// source must preserve the original roles, advice and model reservations.
	attempts := func(p WorkflowPreview) [4]*workflowAttempt {
		return [4]*workflowAttempt{&p.First, &p.Repair, p.ReviewFirst, p.ReviewRepair}
	}
	baseline := map[string][4]*workflowAttempt{}
	for _, source := range sources {
		req := workflowInput(t, e, "", `{}`)
		req.Source = source
		p, err := e.PreviewWorkflow(req)
		if err != nil {
			t.Fatal(err)
		}
		baseline[source] = attempts(p)
	}
	for _, template := range templates {
		for i, source := range sources {
			t.Run(template.ID+"/"+source, func(t *testing.T) {
				req := workflowInput(t, e, template.ID, `{}`)
				req.TemplateScope, req.Source = "source", source
				p, err := e.PreviewWorkflow(req)
				if err != nil {
					t.Fatal(err)
				}
				release := template.ID == "release"
				names := []string{template.Name + " · 分析", template.Name + " · 复核"}
				if release {
					names = []string{template.Name}
				}
				if p.Template != template.ID || p.TemplateScope != "source" || p.Source != source ||
					len(p.Changes) != len(names) || len(p.Agents.Specialists) != 1+len(names) {
					t.Fatal("wrong template scope or number of roles", p.Changes)
				}
				warnings := strings.Join(p.Warnings, " ")
				if !strings.Contains(warnings, "所有仓库") || !strings.Contains(warnings, "同来源") || strings.Contains(warnings, "所有仓库和来源") {
					t.Fatal("misleading scope warning", warnings)
				}
				unchanged := p.Agents
				unchanged.Specialists = unchanged.Specialists[:1]
				if !bytes.Equal(before, teamJSON(t, unchanged)) {
					t.Fatal("changed existing prompts, model options or role restrictions")
				}
				for j, s := range p.Agents.Specialists[1:] {
					stage := "review"
					if !release && j == 0 {
						stage = "plan"
					}
					if s.Name != names[j] || s.Stage != stage || s.Parallel != release || !s.Enabled || s.When != "" ||
						!slices.Equal(s.Sources, []string{source}) || !strings.Contains(s.Prompt, "[ForgePilot/"+template.ID+"/"+stage+"]") {
						t.Fatal("incorrect generated specialist", s)
					}
				}
				for phase, a := range attempts(p) {
					if a == nil {
						t.Fatal("missing dispatch preview", phase)
					}
					var found []string
					for _, wave := range a.Waves {
						for _, role := range wave.Roles {
							if slices.Contains(names, role.Name) {
								found = append(found, role.Name)
								if release && wave.Wave != 1 || phase >= 2 && len(role.AdviceFrom) != 0 {
									t.Fatal("wrong wave or replayed advice", phase, wave)
								}
							}
						}
					}
					want := names
					if phase >= 2 {
						want = names[len(names)-1:]
					}
					if !slices.Equal(found, want) {
						t.Fatal("wrong roles in dispatch preview", phase, found)
					}
				}
				req.Values["agents"] = teamJSON(t, p.Agents)
				again, err := e.PreviewWorkflow(req)
				if err != nil || len(again.Changes) != 0 || !reflect.DeepEqual(again.Agents, p.Agents) ||
					!reflect.DeepEqual(attempts(again), attempts(p)) {
					t.Fatal("reapplying a source template changed its configuration or dispatch", err)
				}
				req.Template, req.TemplateScope, req.Source = "", "", sources[(i+1)%len(sources)]
				other, err := e.PreviewWorkflow(req)
				if err != nil || !reflect.DeepEqual(attempts(other), baseline[req.Source]) {
					t.Fatal("template affected unrelated source", req.Source, err)
				}
			})
		}
	}
	if original != digest(e.db) || !bytes.Equal(before, teamJSON(t, e.cfg.team())) || len(rec.requested)+len(rec.publications) != 0 {
		t.Fatal("source previews mutated live settings or ran jobs")
	}
}

func TestWorkflowTemplateSourceReuseAndConflicts(t *testing.T) {
	e, _ := liveHarness(t)
	for _, id := range []string{"dependencies", "release"} {
		t.Run(id, func(t *testing.T) {
			req := workflowInput(t, e, id, `{"agents":{"planner":{"enabled":true}}}`)
			req.TemplateScope = "source"
			p, err := e.PreviewWorkflow(req)
			if err != nil {
				t.Fatal(err)
			}
			// Reuse edited roles by marker even after every name has changed.
			for i := range p.Agents.Specialists {
				s := &p.Agents.Specialists[i]
				s.Enabled, s.Model, s.Name = false, "edited-model", "custom "+s.Stage
				s.Prompt += "\nKeep local guidance"
				s.AdviceFrom, s.MaxTokens = AdviceSources{"规划"}, 2048
			}
			req.Values["agents"] = teamJSON(t, p.Agents)
			reused, err := e.PreviewWorkflow(req)
			for i := range p.Agents.Specialists {
				p.Agents.Specialists[i].Enabled = true
			}
			if err != nil || len(reused.Changes) != len(p.Agents.Specialists) || !reflect.DeepEqual(reused.Agents, p.Agents) {
				t.Fatal("edited specialist was replaced instead of enabled", err)
			}
			for _, tc := range []struct {
				name   string
				stored SpecialistSources
				scope  TemplateScope
				source string
			}{
				{"global-to-source", nil, "source", "issue"},
				{"source-to-global", SpecialistSources{"issue"}, "", "issue"},
				{"different-source", SpecialistSources{"issue"}, "source", "manual"},
				{"overlapping-sources", SpecialistSources{"issue", "ci"}, "source", "issue"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for i := range p.Agents.Specialists {
						p.Agents.Specialists[i].Sources = tc.stored
					}
					req.TemplateScope, req.Source = tc.scope, tc.source
					req.Values["agents"] = teamJSON(t, p.Agents)
					if _, err := e.PreviewWorkflow(req); err == nil || !strings.Contains(err.Error(), "来源") {
						t.Fatal("reused a marked role across scopes", err)
					}
				})
			}
		})
	}
}

func TestWorkflowTemplateScopeValidation(t *testing.T) {
	for _, raw := range []string{`null`, `""`, `"global"`, `"Source"`, `"source "`, `"Repo"`, `"repo_source "`, `true`, `1`, `[]`, `{}`} {
		var req WorkflowPreviewRequest
		if json.Unmarshal([]byte(`{"template_scope":`+raw+`}`), &req) == nil {
			t.Fatal("invalid scope silently widened a template", raw)
		}
	}
	e, _ := liveHarness(t)
	for _, tc := range []struct {
		template string
		scope    TemplateScope
		source   string
	}{
		{"", "source", "issue"}, {"dependencies", "global", "issue"},
		{"", "repo", "issue"}, {"", "repo_source", "issue"},
		{"dependencies", "repo", ""}, {"dependencies", "repo_source", "unknown"},
		{"dependencies", "source", ""}, {"dependencies", "source", "unknown"},
	} {
		req := workflowInput(t, e, tc.template, `{}`)
		req.TemplateScope, req.Source = tc.scope, tc.source
		if _, err := e.PreviewWorkflow(req); err == nil {
			t.Fatal("invalid scoped request accepted", tc)
		}
	}
}

func TestWorkflowPreviewUsesDispatchRules(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Providers = []Provider{{ID: "partner", Endpoint: "https://partner.invalid/v1"}}
	req := workflowInput(t, e, "", `{
		"agents":{
			"main":{"model":"base","fallback":{"model":"backup","input_per_million_usd":4}},
			"planner":{"enabled":true},"repair":{"enabled":true,"model":"repair"},
			"specialists":[
				{"name":"first","stage":"plan","enabled":true,"parallel":true,"when":"first"},
				{"name":"later","stage":"plan","enabled":true,"parallel":true,"when":"first","depends_on":["first"]},
				{"name":"repair-only","stage":"review","enabled":true,"when":"repair"}
			]},
		"model_routes":[{"repo":"demo/checkout","main":{"model":"other"}},
			{"repo":"demo/checkout","source":"issue","main":{"model":"issue","provider":"partner","input_per_million_usd":3},"reviewer":{"model":"judge"}}],
		"require_approval":true,"workflow":{"test_timeout_seconds":48}
	}`)
	p, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Route != 2 || len(p.Changes) != 0 || p.Test.Timeout != 48 || !p.Approval {
		t.Fatal("ignored draft fields", p)
	}
	first, repair := p.First.Waves, p.Repair.Waves
	if len(first) != 4 || len(first[0].Roles) != 2 || first[1].Wave != 2 || first[1].Roles[0].Name != "later" ||
		first[2].Stage != "code" || first[2].Wave != 1 || first[3].Roles[0].Model != "judge" ||
		len(repair) != 4 || len(repair[0].Roles) != 1 || repair[1].Roles[0].Model != "repair" ||
		repair[3].Wave != 2 || repair[3].Roles[0].Name != "repair-only" {
		t.Fatal("wrong waves or conditions")
	}
	writer := first[2].Roles[0]
	if writer.Model != "issue" || writer.Provider != "partner" || writer.Fallback == nil ||
		writer.Fallback.Model != "backup" || writer.Fallback.Provider != "default" || writer.Fallback.Reserved <= 0 ||
		writer.Reserved <= writer.Fallback.Reserved {
		t.Fatal("incorrect provider or fallback", writer)
	}
	cfg, err := overlay(e.cfg, req.Values)
	if err != nil {
		t.Fatal(err)
	}
	for feedback, attempt := range map[string]workflowAttempt{"": p.First, "fix": p.Repair} {
		task := Task{Repo: req.Repo, Source: req.Source, Feedback: feedback}
		price := cfg.routeEstimates().forTask(&task, false)
		var total float64
		for _, wave := range attempt.Waves {
			for _, role := range wave.Roles {
				total += role.Reserved
			}
		}
		if attempt.Reserved != price.AttemptUSD || math.Abs(total-attempt.Reserved) > 1e-12 {
			t.Fatal("cost differs from scheduler", total, price)
		}
	}
}

func TestWorkflowPreviewRejectsConflictsAndLimits(t *testing.T) {
	e, _ := liveHarness(t)
	for _, raw := range []string{
		`{"model_endpoint":"https://elsewhere.invalid"}`,
		`{"agents":{"main":{"unknown":"value"}}}`,
		`{"agents":{"main":{"prompt":"` + strings.Repeat("x", 5999) + `"}}}`,
		`{"daily_usd":0.15}`, // Enough for the existing writer and reviewer only.
		`{"agents":{"specialists":[{"stage":"plan","name":"缺陷修复 · 分析","enabled":true}]}}`,
		`{"agents":{"specialists":[{"stage":"plan","name":"custom","enabled":true,"parallel":true,"depends_on":["missing"]}]}}`,
		`{"agents":{"specialists":[{"stage":"plan","name":"a"},{"stage":"plan","name":"b"},{"stage":"review","name":"c"},{"stage":"review","name":"d"},{"stage":"review","name":"e"}]}}`,
	} {
		if _, err := e.PreviewWorkflow(workflowInput(t, e, "bugfix", raw)); err == nil {
			t.Fatal("invalid template result accepted")
		}
	}
	for _, change := range []func(*WorkflowPreviewRequest){
		func(r *WorkflowPreviewRequest) { r.Template = "unknown" },
		func(r *WorkflowPreviewRequest) { r.Source = "unknown" },
		func(r *WorkflowPreviewRequest) { r.Repo = "unknown/repo" },
		func(r *WorkflowPreviewRequest) { r.Revision = "stale" },
	} {
		req := workflowInput(t, e, "bugfix", `{}`)
		change(&req)
		if _, err := e.PreviewWorkflow(req); err == nil {
			t.Fatal("invalid preview accepted")
		}
	}
	e.cfg.Repos[0].DailyUSD = 0.15
	if _, err := e.PreviewWorkflow(workflowInput(t, e, "quality", `{}`)); err == nil {
		t.Fatal("template bypassed per-repo limit")
	}
}

func TestWorkflowTemplateReviewApprovalWarning(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	draft := workflowInput(t, e, "", `{"require_approval":false}`)
	p, err := e.PreviewWorkflow(draft)
	if err != nil || p.Approval || p.Policy.Approval || p.ReviewFirst == nil || p.ReviewRepair == nil {
		t.Fatal("expected automatic draft policy and two manual review phases", err)
	}
	msg := strings.Join(p.Warnings, " ")
	if !strings.Contains(msg, "常规执行") || !strings.Contains(msg, "单次重审仍需人工批准发布") {
		t.Fatal("preview conflated default and one-off approval", msg)
	}
	current, err := e.PreviewWorkflow(workflowInput(t, e, "", `{}`))
	if err != nil || !current.Approval || strings.Contains(strings.Join(current.Warnings, " "), "已关闭") ||
		e.revision() != draft.Revision || len(rec.publications) != 0 || len(rec.requested) != 0 {
		t.Fatal("preview changed settings or issued requests", err)
	}
}

func TestWorkflowTemplateApprovalAndRollback(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	req := workflowInput(t, e, "release", `{}`)
	p, err := e.PreviewWorkflow(req)
	if err != nil || len(p.First.Waves) != 2 || len(p.First.Waves[1].Roles) != 2 {
		t.Fatal("missing parallel independent reviewer", err)
	}
	s := &p.Agents.Specialists[0]
	s.Enabled, s.Model, s.Name = false, "custom", "renamed"
	s.Prompt += "\nkeep this"
	req.Values["agents"] = teamJSON(t, p.Agents)
	p, err = e.PreviewWorkflow(req)
	if err != nil || len(p.Changes) != 1 || !p.Agents.Specialists[0].Enabled ||
		p.Agents.Specialists[0].Model != "custom" || !strings.HasSuffix(p.Agents.Specialists[0].Prompt, "keep this") {
		t.Fatal("failed to reuse disabled edited role", err)
	}
	req.Values["agents"] = teamJSON(t, p.Agents)
	if err = e.UpdateSettings(SettingsPatch{Revision: p.Revision, Values: req.Values}); err != nil {
		t.Fatal(err)
	}
	e.step(t.Context())
	task := e.db.Tasks[0]
	if task.Status != "awaiting_approval" || len(task.Calls) != 3 || len(rec.publications) != 0 {
		t.Fatal("saved recipe did not execute both reviews before approval", task.Status, task.Error)
	}
	if err = e.UpdateSettings(SettingsPatch{Revision: e.revision(), Rollback: req.Revision}); err != nil ||
		e.cfg.Team != nil || !e.cfg.Approval {
		t.Fatal("rollback did not restore original team and approval", err)
	}
}
