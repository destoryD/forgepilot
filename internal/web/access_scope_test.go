package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestScopedTokenCannotCrossRepositories(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/payroll", Base: "main", Paths: []string{"checkout/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	h := Handler(e, "admin")
	var etag string
	call := func(key, path, body string, expected int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("%s %s returned %d; want %d", method, path, w.Code, expected)
		}
		etag = w.Header().Get("ETag")
		return w.Body.String()
	}
	for _, item := range []struct {
		json   string
		status int
	}{
		{"null", 400}, {"[]", 400}, {`"demo/checkout"`, 400}, {`["*"]`, 409}, {`["demo/unknown"]`, 409},
		{`["demo/payroll","demo/payroll"]`, 409},
	} {
		call("admin", "access/tokens", `{"name":"bad","role":"operator","days":7,"repositories":`+item.json+"}", item.status)
	}
	issue := func(role string) string {
		var v struct {
			Token string
			Entry pilot.AccessEntry
		}
		raw := call("admin", "v1/access/tokens", `{"name":"ops","role":"`+role+`","days":7,"repositories":["demo/checkout"]}`, 200)
		if json.Unmarshal([]byte(raw), &v) != nil || v.Token == "" || v.Entry.Scope != "selected" || !v.Entry.AllowsRepo("demo/checkout") {
			t.Fatal("invalid grant")
		}
		return v.Token
	}
	op, approver, viewer := issue("operator"), issue("approver"), issue("viewer")
	call("admin", "pause", `{"paused":true}`, 200)
	call("admin", "tasks", `{"repo":"demo/payroll","title":"private-title"}`, 200)
	call(op, "tasks", `{"repo":"demo/checkout","title":"safe-title"}`, 200)
	call("admin", "goals", `{"repo":"demo/payroll","title":"private-goal","steps":[{"title":"private-task"}]}`, 200)
	call(op, "v1/goals", `{"repo":"demo/checkout","title":"safe-goal","steps":[{"title":"safe-task"}]}`, 200)
	var full pilot.State
	if json.Unmarshal([]byte(call("admin", "state", "", 200)), &full) != nil || len(full.Tasks) != 4 {
		t.Fatal("unexpected task count")
	}
	hidden, visible := "", ""
	for _, task := range full.Tasks {
		if task.Title == "private-title" {
			hidden = task.ID
		}
		if task.Title == "safe-title" {
			visible = task.ID
		}
	}
	if hidden == "" || visible == "" {
		t.Fatal("missing test data")
	}
	adminTag := etag
	for _, key := range []string{op, approver, viewer} {
		etag = adminTag
		raw := call(key, "v1/state", "", 200)
		if etag == "" || etag == adminTag || !strings.Contains(raw, visible) {
			t.Fatal("invalid scoped state or validator")
		}
		if call(key, "state", "", 304) != "" {
			t.Fatal("unexpected 304 body")
		}
		raw += call(key, "goals", "", 200) + call(key, "v1/access/me", "", 200)
		if !strings.Contains(raw, "safe-goal") || strings.Contains(raw, "private-") || strings.Contains(raw, "demo/payroll") || strings.Contains(raw, hidden) {
			t.Fatal("private data in scoped response")
		}
		for _, p := range []string{"metrics", "settings", "access", "schedules"} {
			call(key, p, "", 403)
		}
	}
	_, before := e.AccessList()
	for _, v := range []struct{ path, body string }{
		{"pause", `{"paused":false}`}, {"scan", "{}"}, {"scan", `{"repo":"demo/payroll"}`},
		{"v1/tasks", `{"repo":"demo/payroll","title":"secret"}`}, {"v1/goals", `{"repo":"demo/payroll"}`},
		{"goals/preview", `{"repo":"demo/payroll","outline":"- item"}`},
		{"knowledge?repo=demo%2Fpayroll", ""}, {"attempts?id=" + hidden, ""}, {"attempts?id=unknown", ""},
		{"tasks/" + hidden + "/labels", `{"labels":["hold"]}`}, {"v1/tasks/" + hidden + "/pause", "{}"},
		{"tasks/" + hidden + "/cancel", "{}"}, {"sync", fmt.Sprintf(`{"id":%q}`, hidden)},
		{"batch", fmt.Sprintf(`{"ids":[%q,%q],"action":"pause"}`, visible, hidden)},
	} {
		call(op, v.path, v.body, 403)
	}
	call(approver, "v1/decide", fmt.Sprintf(`{"id":%q,"decision":"approve"}`, hidden), 403)
	_, after := e.AccessList()
	if len(after) != len(before) {
		t.Fatal("rejected targets entered accepted audit log")
	}
	if err := json.Unmarshal([]byte(call("admin", "state", "", 200)), &full); err != nil {
		t.Fatal(err)
	}
	for _, task := range full.Tasks {
		if task.Paused || len(task.Labels) > 0 || task.Status != "queued" {
			t.Fatal("partial write across repository boundary")
		}
	}
	call(op, "v1/tasks/"+visible+"/pause", "{}", 200)
	call(op, "knowledge?repo=demo%2Fcheckout", "", 200)
	call(op, "attempts?id="+visible, "", 200)
	call(op, "scan", `{"repo":"demo/checkout","source":"todo"}`, 200)
	call(approver, "decide", fmt.Sprintf(`{"id":%q,"decision":"approve"}`, visible), 409)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h = Handler(e, "admin")
	scoped := call(op, "state", "", 200)
	if strings.Contains(scoped, hidden) || !strings.Contains(scoped, "safe-title") {
		t.Fatal("scope lost on restart")
	}
	call(op, "tasks/"+hidden+"/resume", "{}", 403)
}
