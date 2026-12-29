package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestExecutionLogsHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "org/private", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	auth := map[string]string{"admin": "fixture-only"}
	for _, role := range []string{"operator", "approver", "viewer"} {
		key, _, err := e.MintForRepos("reader", role, 2, []string{"demo/checkout"})
		if err != nil {
			t.Fatal(err)
		}
		auth[role] = key
	}
	for _, item := range []struct{ repo, name string }{{"demo/checkout", "one"}, {"demo/checkout", "two"}, {"org/private", "restricted"}} {
		if err := e.Create(item.repo, item.name, "private details"); err != nil {
			t.Fatal(err)
		}
	}
	h := Handler(e, auth["admin"])
	get := func(role, path, etag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/"+path, nil)
		if role != "" {
			req.Header.Set("Authorization", "Bearer "+auth[role])
		}
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(path, role, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "private details") || role != "admin" && strings.Contains(w.Body.String(), "restricted") {
			t.Fatal("scope leak")
		}
		return w
	}
	get("", "logs", "", 401)
	get("viewer", "v1/logs", "", 403)
	get("approver", "logs", "", 403)
	for _, invalid := range []string{"kind=log&agent=QA", "q=%00", "kind=task", "task=xyz", "task=0123456789aBcDef7", "agent=%FE", "limit=101", "limit=00", "limit=0", "sort=asc", "q=a&q=b", "cursor=none", "repo=../foo", "q=" + strings.Repeat("a", 161)} {
		get("operator", "logs?"+invalid, "", 400)
	}
	response := get("operator", "v1/logs?limit=1", "", 200)
	etag := response.Header().Get("ETag")
	if etag == "" || get("operator", "logs?limit=1", etag, 304).Body.Len() != 0 {
		t.Fatal("validator missing")
	}
	var page struct {
		Total  int
		Events []struct{ Task, Kind, Repo string }
		Next   string `json:"next_cursor"`
	}
	if json.Unmarshal(response.Body.Bytes(), &page) != nil || page.Total != 2 || len(page.Events) != 1 || page.Events[0].Kind != "log" || page.Events[0].Repo != "demo/checkout" || page.Next == "" {
		t.Fatal(page)
	}
	next := "logs?limit=1&cursor=" + url.QueryEscape(page.Next)
	get("admin", next, "", 409)
	get("operator", next, "", 200)
	if !strings.Contains(get("operator", "logs?repo=org%2Fprivate", "", 200).Body.String(), `"total":0`) {
		t.Fatal("unauthorized count")
	}
	if !strings.Contains(get("admin", "logs", etag, 200).Body.String(), `"total":3`) {
		t.Fatal("missing authorized rows")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	get("operator", next, "", 409)
	get("operator", "logs?limit=1", etag, 200)
}
