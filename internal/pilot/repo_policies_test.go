package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestRepoPolicyValidationAndComposition(t *testing.T) {
	e, _ := liveHarness(t)
	repo := e.cfg.Repos[0].Name
	row := func(extra string) string { return fmt.Sprintf(`{"repo":%q,%s}`, repo, extra) }
	draft := func(list string) string { return `{"repo_policies":` + list + `}` }
	rev := e.revision()
	bad := func(raw string) {
		t.Helper()
		patch := policyPatch(t, e, raw)
		_, a := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: rev, Repo: repo, Source: "manual", Values: patch.Values})
		_, b := e.PreviewPrompts(PromptPreviewRequest{Revision: rev, Repo: repo, Values: patch.Values})
		if a == nil || b == nil || e.UpdateSettings(patch) == nil || e.revision() != rev {
			t.Fatal("bad policy accepted", len(raw))
		}
	}
	for _, raw := range []string{`null`, `{}`, `[null]`, `[{}]`, `[{"repo":"unknown/project"}]`,
		`[{"repo":"` + strings.ToUpper(repo) + `"}]`,
		"[" + row(`"manual_ci":true`) + "," + row(`"manual_ci":false`) + "]"} {
		bad(draft(raw))
	}
	for _, extra := range []string{`"max_files":51`, `"max_lines":5001`, `"max_files":1.5`, `"max_lines":-1`, `"test_timeout_seconds":901`, `"manual_ci":1`, `"require_approval":null`, `"manual_review":null`, `"max_lines":null`, `"code_prompt_template":null`, `"review_prompt_template":"missing"`, `"code_prompt_template":"bad id"`, `"Manual_CI":true`, `"test_image":"unsafe"`, `"paths":[]`, `"max_files":1,"max_files":2`} {
		bad(draft("[" + row(extra) + "]"))
	}
	first := strings.Repeat("x", 1998)
	second := strings.Repeat("节", 1333) + "!"
	recipe := func(a string) string {
		return fmt.Sprintf(`{"agents":{"main":{"prompt_template":"shared","prompt":"lead"},"repair":{"enabled":false,"prompt":%q},"reviewer":{"prompt_template":"project"}},"prompt_templates":[{"id":"shared","name":"Base","body":"global"},{"id":"project","name":"Project","body":%q}],"repo_policies":[{"repo":%q,"code_prompt_template":"project","review_prompt_template":"project","manual_review":true}]}`, a, second, repo)
	}
	bad(recipe(first + "a"))
	applyPolicy(t, e, recipe(first))
	rev = e.revision()
	bad(`{"prompt_templates":[{"id":"shared","name":"Base","body":"global"}]}`)
	req := promptRequest(t, e, `{}`)
	current, err := e.PreviewPrompts(req)
	if err != nil || current.Roles[0].Prompt != "global\n\nlead" || current.Roles[0].RepoTemplate != "" {
		t.Fatal("global preview", err)
	}
	req.Repo = repo
	view, err := e.PreviewPrompts(req)
	if err != nil || view.Repo != repo || view.Roles[0].Prompt != "global\n\nlead\n\n"+second || view.Roles[0].RepoTemplate != "project" ||
		view.Roles[1].Prompt != second || view.Roles[2].RepoTemplate != "" || view.Roles[3].Bytes != 6000 || view.Roles[3].Enabled {
		t.Fatal("wrong composite prompt", err)
	}
	if e.cfg.Team.Main.Prompt != "lead" || e.cfg.Team.Repair.Prompt != first {
		t.Fatal("shared prompt mutated")
	}
	req.Repo = "unknown/project"
	if _, err = e.PreviewPrompts(req); err == nil {
		t.Fatal("unknown preview repo")
	}
}

func TestRepoPolicyPersistenceResetAndHistory(t *testing.T) {
	cfg, err := ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	name := cfg.Repos[0].Name
	cfg.Workflow = &Workflow{ManualCI: true, TestTimeout: 80}
	cfg.RepoPolicies = RepoPolicies{{Repo: name, Files: 2, Lines: 5000, Approval: true, TestTimeout: 150, ManualReview: true}}
	open := func() *Engine {
		t.Helper()
		e, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	before := e.Settings(true)
	effective := cfg.effectivePolicy(name)
	if effective.Files != 2 || effective.Lines != cfg.Lines || effective.TestTimeout != 80 || !effective.Approval || !effective.ManualCI || !effective.ManualReview {
		t.Fatal("loosened global policy", effective)
	}
	applyPolicy(t, e, `{"repo_policies":[]}`)
	if e.cfg.effectivePolicy(name).Approval || len(e.cfg.RepoPolicies) != 0 || !slices.Contains(e.Settings(true).Overrides, "repo_policies") ||
		string(e.db.Settings.Values["repo_policies"]) != "[]" {
		t.Fatal("explicit clear lost")
	}
	clearID := e.revision()
	e.Close()
	e = open()
	if e.revision() != clearID || e.cfg.effectivePolicy(name).Approval {
		t.Fatal("cleared override did not survive restart")
	}
	diff, err := e.PreviewVersion(before.Revision)
	if err != nil || !bytes.Contains(diff.Changes["repo_policies"], []byte(name)) {
		t.Fatal("history preview", err)
	}
	if err = e.UpdateSettings(SettingsPatch{Revision: clearID, Rollback: before.Revision}); err != nil {
		t.Fatal(err)
	}
	if !e.cfg.effectivePolicy(name).Approval || len(e.db.Settings.Values) > 0 {
		t.Fatal("failed rollback")
	}
	diff, err = e.PreviewVersion(clearID)
	if err != nil || string(diff.Changes["repo_policies"]) != "[]" {
		t.Fatal("empty historical target", err)
	}
	applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","max_files":1}]}`)
	if e.cfg.effectivePolicy(name).Approval || e.cfg.effectivePolicy(name).Files != 1 || cfg.RepoPolicies[0].Files != 2 {
		t.Fatal("stale or shared override")
	}
	if err = e.UpdateSettings(SettingsPatch{Revision: e.revision(), Reset: true}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = open()
	defer e.Close()
	if e.cfg.effectivePolicy(name) != effective {
		t.Fatal("reset not persisted")
	}
}

func TestRepoPolicyOfflineGuard(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	if bytes.Contains(mustMarshalPolicy(t, cfg), []byte("repo_policies")) {
		t.Fatal("old deployment fingerprint changed")
	}
	file := filepath.Join(cfg.Data, "demo.json")
	for _, raw := range []string{`null`, `[null]`, `[{"repo":"owner/name","manual_review":null}]`, `[{"repo":"owner/name","max_files":51}]`, `[{"repo":"owner/name","max_lines":1,"Max_lines":2}]`, `[{"repo":"owner/name","unsafe":true}]`} {
		for _, hist := range []bool{false, true} {
			settings := `{"values":{"repo_policies":` + raw + `}}`
			if hist {
				settings = `{"history":[` + settings + `]}`
			}
			src := []byte(`{"mode":"demo","schema_version":5,"settings":` + settings + `}`)
			if CheckState("demo", bytes.NewReader(src)) == nil {
				t.Fatal("accepted broken stored policy", raw)
			}
			if err := os.WriteFile(file, src, 0600); err != nil {
				t.Fatal(err)
			}
			if e, err := Open(cfg, nil, nil, nil); err == nil {
				e.Close()
				t.Fatal("started with broken stored policy")
			}
			if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, src) {
				t.Fatal("rewritten invalid state", err)
			}
		}
	}
}

func mustMarshalPolicy(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRepoPolicyScaleAndScope(t *testing.T) {
	cfg := Defaults()
	cfg.PromptTemplates = []PromptTemplate{{ID: "shared", Name: "Local", Body: "Hello"}}
	for i := range 257 {
		name := fmt.Sprintf("tenant/app-%d", i)
		cfg.Repos = append(cfg.Repos, Repo{Name: name, Base: "main", Paths: []string{"src/"}})
		cfg.RepoPolicies = append(cfg.RepoPolicies, RepoPolicy{Repo: name, CodeTemplate: agent.PromptTemplateID("shared"), Approval: i%2 == 0})
	}
	if cfg.Validate() == nil {
		t.Fatal("oversize accepted")
	}
	cfg.RepoPolicies = cfg.RepoPolicies[:256]
	cfg.Data = t.TempDir()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	v := e.dashboardLocked(AccessEntry{Scope: "selected", Repositories: []string{cfg.Repos[0].Name, cfg.Repos[1].Name}})
	if len(v.RepoLimits) != 2 || !v.RepoLimits[cfg.Repos[0].Name].Approval || v.RepoLimits[cfg.Repos[1].Name].Approval || v.Approval {
		t.Fatal("approval scope")
	}
}
