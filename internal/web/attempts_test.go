package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

func TestAttemptRouteIsScopedAndReadOnly(t *testing.T) {
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	const root = "attempt-test-admin"
	const id = "ab1234567890fedc"
	now := time.Now().UTC()
	task := &pilot.Task{ID: id, Repo: cfg.Repos[0].Name, Base: cfg.Repos[0].Base, Branch: "generated/preview", Status: "pr_open", Attempt: 1, Max: 2}
	a := pilot.AttemptRecord{Attempt: 1, Started: now, Finished: now, Status: "pr_open", Calls: 2, Files: []string{"checkout/x"}, Diff: "+only-in-older-patch"}
	seed := pilot.State{Schema: 1, Mode: "demo", Tasks: []*pilot.Task{task}, History: map[string][]pilot.AttemptRecord{id: {a}}}
	b, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg.Data, "demo.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := Handler(e, root)
	request := func(method, token, path string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/"+path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s status=%d expected=%d", method, path, w.Code, code)
		}
		if code != 200 && strings.Contains(w.Body.String(), "only-in-older-patch") {
			t.Fatal("history in error")
		}
		return w.Body.String()
	}
	path := "attempts?id=" + id
	request("GET", "", path, 401)
	request("GET", "bad", path, 401)
	for _, raw := range []string{"attempts", "attempts?id=", "attempts?id=..%2F..", path + "&id=" + id, path + "&repo=other"} {
		request("GET", root, raw, 400)
	}
	request("GET", root, "attempts?id=missing", 404)
	request("POST", root, path, 404)
	for _, role := range []string{"viewer", "approver", "operator", "admin"} {
		token := root
		if role != "admin" {
			token, _, err = e.MintToken(role, role, 1)
			if err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(request("GET", token, "state", 200), "only-in-older-patch") {
			t.Fatal("polling leaked prior patch")
		}
		for _, prefix := range []string{"", "v1/"} {
			if role == "viewer" || role == "approver" {
				request("GET", token, prefix+path, 403)
				request("HEAD", token, prefix+path, 403)
				continue
			}
			s := request("GET", token, prefix+path, 200)
			if !strings.Contains(s, "only-in-older-patch") || strings.Contains(s, "generated/preview") || strings.Contains(s, token) {
				t.Fatal("incorrect attempt response")
			}
		}
	}
}
