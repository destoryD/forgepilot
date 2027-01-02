package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestWorkflowTemplatesHTTP(t *testing.T) {
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const root = "fixture-root"
	h := Handler(e, root)
	call := func(token, path, body string, want int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s got %d, want %d", path, w.Code, want)
		}
		return w.Body.String()
	}
	rev := e.Settings(true).Revision
	body := `{"revision":"` + rev + `","repo":"demo/checkout","source":"ci","template":"ci","values":{"disabled_repos":["demo/checkout"],"require_approval":true}}`
	const catalog, preview = "v1/workflows/templates", "workflows/preview"
	scopedBody := strings.Replace(body, `"template":"ci"`, `"template":"dependencies","template_scope":"source"`, 1)
	call("", catalog, "", 401)
	call("", preview, body, 401)
	for _, role := range []string{"viewer", "operator", "approver"} {
		key, _, err := e.MintToken("workflow", role, 1)
		if err != nil {
			t.Fatal(err)
		}
		call(key, catalog, "", 403)
		call(key, preview, body, 403)
		call(key, "v1/"+preview, scopedBody, 403)
		call(key, preview, strings.Replace(scopedBody, `"template_scope":"source"`, `"template_scope":"repo_source"`, 1), 403)
	}
	_, before := e.AccessList()
	var items struct {
		Templates []pilot.WorkflowTemplate
		Sources   []string
	}
	if err := json.Unmarshal([]byte(call(root, catalog, "", 200)), &items); err != nil || len(items.Templates) != 10 || len(items.Sources) == 0 {
		t.Fatal("incomplete catalog")
	}
	data := call(root, "v1/"+preview, body, 200)
	var p pilot.WorkflowPreview
	if err := json.Unmarshal([]byte(data), &p); err != nil || p.Mode != "demo" || p.Revision != rev ||
		p.First.Reserved != 0 || p.Repair.Reserved != 0 || p.Test.Kind != "demo" || p.Test.Timeout != 0 ||
		!p.Approval || len(p.Changes) == 0 || len(p.Warnings) < 3 || strings.Contains(data, root) {
		t.Fatal("incorrect demo preview", err)
	}
	call(root, preview, strings.Replace(body, rev, "stale", 1), 409)
	call(root, preview, strings.Replace(body, `"require_approval"`, `"bogus"`, 1), 409)
	call(root, preview, strings.Replace(body, `"values"`, `"unknown"`, 1), 400)
	call(root, preview, strings.Replace(body, `"template"`, `"template":"ci","template"`, 1), 400)
	if strings.Contains(data, `"template_scope"`) || !strings.Contains(p.Agents.Main.Prompt, "[ForgePilot/ci/writer]") {
		t.Fatal("legacy global template changed")
	}
	for _, path := range []string{preview, "v1/" + preview} {
		var scoped pilot.WorkflowPreview
		raw := call(root, path, scopedBody, 200)
		if err := json.Unmarshal([]byte(raw), &scoped); err != nil || scoped.TemplateScope != "source" ||
			scoped.Template != "dependencies" || scoped.Source != "ci" || scoped.Revision != rev ||
			len(scoped.Changes) != 2 || !scoped.Approval || strings.Contains(scoped.Agents.Main.Prompt, "[ForgePilot/") ||
			strings.Contains(scoped.Agents.Reviewer.Prompt, "[ForgePilot/") || len(scoped.Agents.Specialists) < 2 {
			t.Fatal("scoped template changed fixed profiles or policy", err)
		}
		roles := scoped.Agents.Specialists
		for i, s := range roles[len(roles)-2:] {
			if !s.Enabled || len(s.Sources) != 1 || s.Sources[0] != "ci" ||
				s.Stage != []string{"plan", "review"}[i] || !strings.Contains(s.Prompt, "[ForgePilot/dependencies/"+s.Stage+"]") {
				t.Fatal("wrong scoped specialist")
			}
		}
		team, err := json.Marshal(scoped.Agents)
		if err != nil {
			t.Fatal(err)
		}
		reapply := strings.Replace(scopedBody, `"values":{`, `"values":{"agents":`+string(team)+`,`, 1)
		call(root, path, strings.Replace(reapply, `"source":"ci"`, `"source":"issue"`, 1), 409)
		call(root, path, strings.Replace(reapply, `"template_scope":"source",`, "", 1), 409)
		call(root, path, strings.Replace(scopedBody, `"dependencies"`, `""`, 1), 409)
		for _, scope := range []pilot.TemplateScope{"repo", "repo_source"} {
			limited := strings.Replace(scopedBody, `"template_scope":"source"`, `"template_scope":"`+string(scope)+`"`, 1)
			// Use a fresh response so omitted source filters cannot inherit the
			// previous example's slice during unmarshalling.
			var candidate pilot.WorkflowPreview
			reply := call(root, path, limited, 200)
			if err := json.Unmarshal([]byte(reply), &candidate); err != nil || candidate.TemplateScope != scope ||
				candidate.Repo != "demo/checkout" || candidate.Source != "ci" || candidate.Revision != rev ||
				candidate.Template != "dependencies" || !candidate.Approval || len(candidate.Changes) != 2 ||
				len(candidate.Agents.Specialists) != len(roles) || candidate.Agents.Main.Prompt != scoped.Agents.Main.Prompt ||
				candidate.Agents.Reviewer.Prompt != scoped.Agents.Reviewer.Prompt {
				t.Fatalf("%s %s: incorrect candidate or fixed-role change: %v", path, scope, err)
			}
			var sources []string
			if scope == "repo_source" {
				sources = []string{"ci"}
			}
			for _, role := range candidate.Agents.Specialists[len(roles)-2:] {
				if !role.Enabled || !slices.Equal(role.Repositories, []string{candidate.Repo}) || !slices.Equal(role.Sources, sources) {
					t.Fatalf("%s %s: specialist missing scope", path, scope)
				}
			}
			call(root, path, strings.Replace(limited, "demo/checkout", "unknown/repo", 1), 409)
			call(root, path, strings.Replace(limited, `"dependencies"`, `""`, 1), 409)
		}
		for _, bad := range []string{`null`, `""`, `"global"`, `"issue"`, `true`, `{}`, `["source"]`, `"source","template_scope":"source"`} {
			call(root, path, strings.Replace(scopedBody, `"template_scope":"source"`, `"template_scope":`+bad, 1), 400)
		}
	}
	_, after := e.AccessList()
	if len(after) != len(before) || e.Settings(true).Revision != rev {
		t.Fatal("read-only requests changed state")
	}
}
