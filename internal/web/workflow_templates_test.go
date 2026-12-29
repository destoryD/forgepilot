package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	call("", catalog, "", 401)
	call("", preview, body, 401)
	for _, role := range []string{"viewer", "operator", "approver"} {
		key, _, err := e.MintToken("workflow", role, 1)
		if err != nil {
			t.Fatal(err)
		}
		call(key, catalog, "", 403)
		call(key, preview, body, 403)
	}
	_, before := e.AccessList()
	var items struct {
		Templates []pilot.WorkflowTemplate
		Sources   []string
	}
	if err := json.Unmarshal([]byte(call(root, catalog, "", 200)), &items); err != nil || len(items.Templates) != 9 || len(items.Sources) == 0 {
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
	_, after := e.AccessList()
	if len(after) != len(before) || e.Settings(true).Revision != rev {
		t.Fatal("read-only requests changed state")
	}
}
