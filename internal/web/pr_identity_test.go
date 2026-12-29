package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
	"forgepilot/internal/testhttp"
)

// Run the real API, persistence and GitHub adapter against a local GitHub
// detail endpoint. No check-run access or additional repository reads.
func TestPullIdentityHTTP(t *testing.T) {
	const id = "abc123deafbeef90"
	const repo = "demo/checkout"
	const root = "fixture-root-user"
	head := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	var ids, reads atomic.Int64
	ids.Store(9007199254740993)
	github := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != "GET" || r.URL.Path != "/repos/demo/checkout/pulls/9" || r.Header.Get("Authorization") != "Bearer fixture-test" {
			t.Errorf("unexpected GitHub operation %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":%d,"number":9,"state":"open","merged":false,"mergeable":true,"draft":true,
   "html_url":"https://github.com/demo/checkout/pull/9","head":{"ref":"forgepilot/%s","sha":"%s","repo":{"id":9007199254740995,"full_name":"demo/checkout"}},
   "base":{"ref":"main","sha":"%s","repo":{"id":9007199254740995,"full_name":"demo/checkout"}}}`, ids.Load(), id, head, base)
	})
	old := http.DefaultTransport
	http.DefaultTransport = github.Client.Transport
	defer func() { http.DefaultTransport = old }()
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://model.invalid/v1", "test"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
	file := filepath.Join(cfg.Data, "live.json")
	raw := fmt.Sprintf(`{"mode":"live","paused":true,"schema_version":7,"tasks":[{"id":"%s","repo":"demo/checkout","base":"main","head":"%s","branch":"forgepilot/%s","pr_url":"https://github.com/demo/checkout/pull/9","pr_number":9,"max_attempts":2,"attempt":1,"status":"pr_open"}]}`, id, head, id)
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *pilot.Engine {
		t.Helper()
		e, err := pilot.Open(cfg, &forge.Client{BaseURL: github.URL, Token: "fixture-test"}, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("unexpected test")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
	h := Handler(e, root)
	const task = "tasks/" + id
	const bind = task + "/identity"
	const preview = bind + "/preview"
	do := func(token, path, body string, expected int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != expected || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body.String())
		}
		if !strings.HasSuffix(path, "/preview") && (strings.Contains(w.Body.String(), "900719925474099") || strings.Contains(w.Body.String(), "pr_bindings")) {
			t.Fatal("numeric identities exposed outside admin preview")
		}
		return w.Body.String()
	}
	do("", preview, "{}", 401)
	for _, role := range []string{"viewer", "operator", "approver"} {
		token, _, err := e.MintToken("review-"+role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, prefix := range []string{"", "v1/"} {
			do(token, prefix+preview, "{}", 403)
			do(token, prefix+bind, "{}", 403)
		}
		if !strings.Contains(do(token, task, "", 200), `"pr_identity":"legacy"`) {
			t.Fatal("missing legacy indicator")
		}
		if role == "operator" {
			do(token, "sync", `{"id":"`+id+`"}`, 409)
		}
	}
	do(root, preview, `{"repo":"other"}`, 400)
	do(root, bind, `{"confirmed":false}`, 409)
	do(root, bind, `{"confirmed":true,"revision":"abc","revision":"another"}`, 400)
	if reads.Load() != 0 {
		t.Fatal("unauthorized preview contacted remote")
	}
	v := do(root, "v1/"+preview, "{}", 200)
	var info struct{ Repo, Revision string }
	var a map[string]any
	if err := json.Unmarshal([]byte(v), &a); err != nil || a["repo_id"] != "9007199254740995" || a["pr_id"] != "9007199254740993" || a["head"] != head || a["state"] != "open" {
		t.Fatal("lossy preview", v)
	}
	if json.Unmarshal([]byte(v), &info) != nil || info.Repo != repo || len(info.Revision) != 64 {
		t.Fatal("missing revision")
	}
	confirm := `{"revision":"` + info.Revision + `","confirmed":true}`
	ids.Add(1)
	do(root, bind, confirm, 409)
	if !strings.Contains(do(root, task, "", 200), `"pr_identity":"legacy"`) {
		t.Fatal("observed replacement persisted")
	}
	ids.Add(-1)
	do(root, "v1/"+bind, confirm, 200)
	do(root, bind, confirm, 409)
	if reads.Load() != 3 {
		t.Fatal("unexpected remote operations", reads.Load())
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	h = Handler(open(), root)
	if !strings.Contains(do(root, task, "", 200), `"pr_identity":"verified"`) {
		t.Fatal("lost confirmation after restart")
	}
	do(root, preview, "{}", 409)
	for _, path := range []string{"state", "state?view=summary", "state?view=report", "access"} {
		do(root, path, "", 200)
	}
	stored, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(stored), `"pr_id":9007199254740993`) || !strings.Contains(string(stored), `"repo_id":9007199254740995`) || strings.Count(string(stored), `"pr.identity"`) != 1 {
		t.Fatal("incorrect persistent binding")
	}
}
