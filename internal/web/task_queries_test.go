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

func TestTaskQueryHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const admin = "root-fixture"
	h := Handler(e, admin)
	get := func(token, path, prior string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/"+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if prior != "" {
			req.Header.Set("If-None-Match", prior)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s returned %d, expected %d", path, w.Code, code)
		}
		if code == 200 || code == 304 {
			if w.Header().Get("ETag") == "" || w.Header().Get("X-State-Tag") == "" ||
				(code == 304 && (w.Body.Len() != 0 || w.Header().Get("ETag") != prior)) {
				t.Fatal("invalid conditional response", path, w.Header())
			}
		}
		return w
	}
	const summary = "state?view=summary"
	const report = "state?view=report"
	const page = "tasks?limit=1&sort=created_at"
	reader, _, err := e.MintForRepos("viewer", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{summary, report, "tasks"} {
		if data := get(reader, path, "", 200).Body.String(); !strings.Contains(data, `"tasks":[]`) {
			t.Fatal("empty results must be arrays")
		}
	}
	for _, input := range [][2]string{{"demo/checkout", "first"}, {"demo/checkout", "second"}, {"demo/private", "restricted"}} {
		if err := e.Create(input[0], input[1], "long description"); err != nil {
			t.Fatal(err)
		}
	}
	data := get(admin, "state", "", 200)
	var all struct {
		Tasks []pilot.Task `json:"tasks"`
	}
	if err := json.Unmarshal(data.Body.Bytes(), &all); err != nil || len(all.Tasks) != 3 {
		t.Fatal(err)
	}
	hidden, detail := "tasks/"+all.Tasks[0].ID, "tasks/"+all.Tasks[1].ID
	generations := map[string]bool{}
	validators := map[string]bool{}
	for _, path := range []string{"state", summary, report, page, detail} {
		get("", path, "", 401)
		w := get(reader, path, "", 200)
		tag := w.Header().Get("ETag")
		state := w.Header().Get("X-State-Tag")
		if validators[tag] || state == data.Header().Get("X-State-Tag") || strings.Contains(w.Body.String(), "restricted") ||
			strings.Contains(w.Body.String(), "demo/private") || strings.Contains(w.Body.String(), all.Tasks[0].ID) {
			t.Fatal("validator collision or out-of-scope data", path)
		}
		generations[state], validators[tag] = true, true
		if cached := get(reader, "v1/"+path, tag, 304); cached.Header().Get("X-State-Tag") != state {
			t.Fatal("API alias did not preserve state generation")
		}
		get(admin, path, tag, 200)
	}
	if len(generations) != 1 {
		t.Fatal("inconsistent X-State-Tag across projections")
	}
	fullTag := get(reader, "state", "", 200).Header().Get("ETag")
	s := get(reader, summary, fullTag, 200)
	if !strings.Contains(s.Body.String(), `"view":"summary"`) || strings.Contains(s.Body.String(), "long description") {
		t.Fatal("missing or oversized summary")
	}
	d := get(reader, detail, s.Header().Get("ETag"), 200)
	for _, key := range []string{`"base":"main"`, `"branch":"forgepilot/`, "long description"} {
		if !strings.Contains(d.Body.String(), key) {
			t.Fatal("incomplete detail", key)
		}
	}
	get(reader, hidden, d.Header().Get("ETag"), 404)
	get(reader, "tasks/0000000000000000", "", 404)
	get(reader, "tasks/future-private", "", 403)
	get(reader, "tasks/bulk", "", 403)
	if body := get(reader, "tasks?repo=demo%2Fprivate", "", 200).Body.String(); !strings.Contains(body, `"total":0`) {
		t.Fatal("repo filter inferred out-of-scope tasks")
	}
	var p struct {
		Next string `json:"next_cursor"`
	}
	if json.Unmarshal(get(reader, page, "", 200).Body.Bytes(), &p) != nil || p.Next == "" {
		t.Fatal("missing cursor")
	}
	next := page + "&cursor=" + url.QueryEscape(p.Next)
	get(reader, next, "", 200)
	get(admin, next, "", 409)
	get(reader, next+"&status=queued", "", 409)
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	get(reader, next, "", 409)
	get(reader, summary, s.Header().Get("ETag"), 200)
	cached := get(reader, detail, d.Header().Get("ETag"), 304)
	if cached.Header().Get("X-State-Tag") == d.Header().Get("X-State-Tag") {
		t.Fatal("stale state header")
	}
	for _, role := range []string{"operator", "approver"} {
		key, _, err := e.MintForRepos(role, role, 1, []string{"demo/checkout"})
		if err != nil {
			t.Fatal(err)
		}
		get(key, detail, "", 200)
		get(key, hidden, "", 404)
		get(key, page, "", 200)
	}
	for _, path := range []string{
		"state?view=unknown", "state?view=summary&view=report", "state?other=x", detail + "?repo=x",
		"tasks?limit=0", "tasks?limit=101", "tasks?limit=01", "tasks?limit=3&limit=3", "tasks?archived=yes",
		"tasks?status=paused", "tasks?paused=True", "tasks?sort=cost", "tasks?source=unknown", "tasks?repo=x",
		"tasks?cursor=abc", "tasks?label=bad%3F", "tasks?search=x", "tasks?q=%00", "tasks?q=%FF",
		"tasks?q=" + strings.Repeat("x", 161), "tasks?q=" + strings.Repeat("x", 4097),
	} {
		get(admin, path, "", 400)
	}
}
