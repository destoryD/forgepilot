package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestPromptTemplatePreviewHTTP(t *testing.T) {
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
	const root = "fixture-preview-root"
	h := Handler(e, root)
	const path = "agents/prompts/preview"
	call := func(token, route, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/"+route, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("route %s status %d expected %d", route, w.Code, status)
		}
		b := w.Body.String()
		for _, s := range []string{root, "private-value", "model-do-not-show", "metadata-only", "Keep the original role", "You propose one", "You are an independent", "You are a read-only"} {
			if strings.Contains(b, s) {
				t.Fatal("leaked information in response", s)
			}
		}
		return b
	}
	revision := e.Settings(true).Revision
	draft := fmt.Sprintf(`{"revision":%q,"values":{"prompt_templates":[{"id":"review","name":"metadata-only","body":"核实测试"}],"agents":{"main":{"model":"model-do-not-show","prompt":"编码"},"reviewer":{"prompt_template":"review","prompt":"再检查"},"specialists":[{"name":"peer","stage":"review","enabled":false,"prompt_template":"review"}]}}}`, revision)
	call("", path, draft, 401)
	for _, role := range []string{"viewer", "approver", "operator"} {
		key, _, err := e.MintToken("prompt-access", role, 1)
		if err != nil {
			t.Fatal(err)
		}
		call(key, path, draft, 403)
		call(key, "v1/"+path, draft, 403)
	}
	file := filepath.Join(cfg.Data, "demo.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{path, "v1/" + path} {
		raw := call(root, url, draft, 200)
		var p pilot.PromptPreview
		if err := json.Unmarshal([]byte(raw), &p); err != nil || p.Revision != revision || len(p.Roles) != 5 {
			t.Fatal("invalid response", err)
		}
		for i, name := range []string{"主 Agent", "审查", "规划", "返修", "peer"} {
			v := p.Roles[i]
			if v.Name != name || v.Stage != []string{"code", "review", "plan", "code", "review"}[i] || v.Enabled != (i < 2) || v.Bytes != len(v.Prompt) || v.Prompt != []string{"编码", "核实测试\n\n再检查", "", "", "核实测试"}[i] || (v.Template == "review") != (i == 1 || i == 4) {
				t.Fatalf("incorrect role %d", i)
			}
		}
	}
	call(root, path, strings.ReplaceAll(draft, revision, "stale"), 409)
	call(root, path, strings.ReplaceAll(draft, "核实测试", "token=private-value"), 409)
	call(root, path, strings.ReplaceAll(draft, `"name":"peer"`, `"name":"peer","api_key":"private-value"`), 409)
	call(root, path, strings.ReplaceAll(draft, `"body"`, `"body":"private-value","body"`), 400)
	call(root, path, strings.ReplaceAll(draft, `"revision"`, `"unknown"`), 400)
	call(root, path, strings.ReplaceAll(draft, `"prompt_template":"review"`, `"prompt_template":"missing"`), 409)
	call(root, path, strings.ReplaceAll(draft, `"prompt_template"`, `"PROMPT_TEMPLATE"`), 409)
	call(root, path, `{"revision":"`+revision+`","values":null}`, 409)
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) || e.Settings(true).Revision != revision || len(e.Settings(true).Config.PromptTemplates) != 0 {
		t.Fatal("preview wrote state or history")
	}
	call(root, "settings", draft, 200)
	rev2 := e.Settings(true).Revision
	if rev2 == revision {
		t.Fatal("settings save failed")
	}
	call(root, path, draft, 409)
	b := call(root, path, `{"revision":"`+rev2+`","values":{}}`, 200)
	if !strings.Contains(b, "核实测试") {
		t.Fatal("saved template was not visible")
	}
}
