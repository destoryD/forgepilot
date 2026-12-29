package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestRepoPolicyHTTP(t *testing.T) {
	const admin = "policy-admin"
	const repo = "demo/checkout"
	e, h, logs := accountServer(t, admin)
	const policies = `"repo_policies":[{"repo":"demo/checkout","require_approval":true,"max_lines":10,"max_files":1,"test_timeout_seconds":4,"code_prompt_template":"local","manual_conflict":true}]`
	const values = `{"agents":{"main":{"prompt":"base"}},"prompt_templates":[{"id":"local","name":"Private","body":"Repo-only reminder"}],` + policies + `}`
	rev := e.Settings(true).Revision
	patch := fmt.Sprintf(`{"revision":%q,"values":%s}`, rev, values)
	preview := fmt.Sprintf(`{"repo":%q,"revision":%q,"values":%s}`, repo, rev, values)
	test := strings.Replace(preview, `"repo":`, `"source":"manual","repo":`, 1)
	routes := map[string]string{"settings": patch, "agents/prompts/preview": preview, "workflows/preview": test}
	for _, role := range []string{"viewer", "operator", "approver"} {
		key, _, err := e.MintForRepos("reader", role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		for path, data := range routes {
			accountHTTP(t, h, key, "v1/"+path, data, 403)
		}
	}
	for path, data := range routes {
		accountHTTP(t, h, "", "v1/"+path, data, 401)
		accountHTTP(t, h, admin, "v1/"+path, strings.Replace(data, `"max_lines":10`, `"max_lines":10,"max_\u006cines":20`, 1), 400)
		accountHTTP(t, h, admin, path, strings.Replace(data, `"max_lines":10`, `"max_lines":null`, 1), 409)
		accountHTTP(t, h, admin, path, strings.Repeat(" ", 512<<10)+data, 413)
	}
	large := strings.Repeat(" ", 130<<10)
	var plan pilot.WorkflowPreview
	if err := json.Unmarshal([]byte(accountHTTP(t, h, admin, "v1/workflows/preview", large+test, 200)), &plan); err != nil || !plan.Approval || plan.Agents.Main.Prompt != "base" ||
		!plan.Policy.ManualConflict || plan.Policy.Files != 1 || plan.Policy.Lines != 10 || plan.Policy.Repo != repo || plan.Policy.TestTimeout != 4 {
		t.Fatal("policy trial mismatch", err)
	}
	var prompts pilot.PromptPreview
	if err := json.Unmarshal([]byte(accountHTTP(t, h, admin, "agents/prompts/preview", large+preview, 200)), &prompts); err != nil || prompts.Repo != repo ||
		len(prompts.Roles) != 4 || prompts.Roles[0].Prompt != "base\n\nRepo-only reminder" || prompts.Roles[0].RepoTemplate != "local" {
		t.Fatal("prompt trial mismatch", err)
	}
	if e.Settings(true).Revision != rev {
		t.Fatal("preview wrote configuration")
	}
	accountHTTP(t, h, admin, "v1/settings", large+patch, 200)
	accountHTTP(t, h, admin, "v1/settings", patch, 409)
	accountHTTP(t, h, admin, "workflows/preview", test, 409)
	view := accountHTTP(t, h, admin, "state?view=summary", "", 200)
	var summary struct {
		Approval bool `json:"require_approval"`
		Repos    map[string]struct {
			Approval bool `json:"require_approval"`
		} `json:"repo_limits"`
	}
	if err := json.Unmarshal([]byte(view), &summary); err != nil || summary.Approval || !summary.Repos[repo].Approval {
		t.Fatal("per-repository approval missing", err)
	}
	for _, s := range []string{"Repo-only reminder", "code_prompt_template", "test_timeout_seconds", "repo_policies"} {
		if strings.Contains(view, s) || strings.Contains(logs.String(), s) {
			t.Fatal("private policy leaked into public view or HTTP logs")
		}
	}
}
