package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

// Check the wire representation separately from the engine types. A missing
// per-plan override means inherit, but both computed limits must include zero.
func scheduleLimitView(t *testing.T, h http.Handler, path string, global, override, effective int) (string, string) {
	t.Helper()
	var board struct {
		Global    *int `json:"scan_limit"`
		Schedules []struct {
			ID, Revision string
			Enabled      bool
			Override     int  `json:"max_new_tasks"`
			Effective    *int `json:"effective_limit"`
		}
	}
	body := accountHTTP(t, h, fixtureRoot, path, "", 200)
	if err := json.Unmarshal([]byte(body), &board); err != nil || len(board.Schedules) != 1 || board.Global == nil || *board.Global != global {
		t.Fatal("unexpected schedule board", body, err)
	}
	s := board.Schedules[0]
	if s.ID == "" || s.Enabled || s.Override != override || s.Effective == nil || *s.Effective != effective ||
		len(s.Revision) != 64 || strings.Trim(s.Revision, "0123456789abcdef") != "" {
		t.Fatal("unexpected schedule limits", body)
	}
	return s.ID, s.Revision
}

func scheduleLimitCommand(id, revision string, n int) string {
	return fmt.Sprintf(`{"action":"limit","id":%q,"revision":%q,"max_new_tasks":%d,"confirm_live":true}`, id, revision, n)
}

func TestScheduleLimitHTTP(t *testing.T) {
	// No workers or listeners. Opening the same temporary volume twice
	// exercises restart recovery without using the engine to edit any plan.
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "mock", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Workflow = &pilot.Workflow{ScanLimit: 3}
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}}}
	open := func() *pilot.Engine {
		t.Helper()
		clients := webhookClients{}
		e, err := pilot.Open(cfg, clients, clients, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("unexpected runner call")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	t.Cleanup(func() { e.Close() })
	h := Handler(e, fixtureRoot)
	const path, versioned = "schedules", "v1/schedules"
	post := func(body string, code int) string {
		t.Helper()
		return accountHTTP(t, h, fixtureRoot, versioned, body, code)
	}
	const create = `{"action":"create","repo":"demo/checkout","source":"issue","cron":"0 9 * * 1-5","enabled":false,"confirm_live":true,"max_new_tasks":10000}`
	post(strings.Replace(create, `"confirm_live":true`, `"confirm_live":false`, 1), 409)
	created := post(create, 200)
	if accountHTTP(t, h, fixtureRoot, path, create, 200) != created {
		t.Fatal("duplicate creation returned a different id")
	}
	post(strings.Replace(create, "10000", "4", 1), 409)
	id, rev := scheduleLimitView(t, h, path, 3, 10000, 3)
	command := scheduleLimitCommand(id, rev, 1)
	post(strings.Replace(create, `"action":`, `"revision":"`+rev+`","action":`, 1), 409)
	post(strings.Replace(command, rev, "obsolete", 1), 409)
	accountHTTP(t, h, "", versioned, command, 401)
	for _, role := range []string{"viewer", "operator", "approver"} {
		for _, scope := range []string{"", `,"repositories":["demo/checkout"]`} {
			body := fmt.Sprintf(`{"role":%q,"name":%q,"days":1%s}`, role, role, scope)
			raw := accountHTTP(t, h, fixtureRoot, "access/tokens", body, 200)
			var grant struct{ Token string }
			if json.Unmarshal([]byte(raw), &grant) != nil || grant.Token == "" {
				t.Fatal("missing delegated token")
			}
			accountHTTP(t, h, grant.Token, path, "", 403)
			accountHTTP(t, h, grant.Token, versioned, command, 403)
			state := accountHTTP(t, h, grant.Token, "state", "", 200)
			if strings.Contains(state, id) || strings.Contains(state, rev) || strings.Contains(state, `"max_new_tasks"`) {
				t.Fatal("private schedule exposed to", role)
			}
		}
	}
	for _, bad := range []string{"null", "true", "-1", "10001", "1.5", `"1"`, "[]"} {
		post(strings.Replace(create, "10000", bad, 1), 400)
		post(strings.Replace(command, `"max_new_tasks":1`, `"max_new_tasks":`+bad, 1), 400)
	}
	for _, field := range []string{`"confirm_live":true`, `"max_new_tasks":1`, `"revision":"` + rev + `"`} {
		post(strings.Replace(command, ","+field, "", 1), 409)
	}
	for _, action := range []string{"enable", "disable", "remove"} {
		for _, extra := range []string{`"max_new_tasks":0`, `"revision":"` + rev + `"`} {
			post(fmt.Sprintf(`{"action":%q,"id":%q,"confirm_live":true,%s}`, action, id, extra), 409)
		}
	}
	if _, got := scheduleLimitView(t, h, versioned, 3, 10000, 3); got != rev {
		t.Fatal("rejected operations changed revision")
	}
	winner := raceScheduleLimit(t, h, id, rev)
	_, persisted := scheduleLimitView(t, h, path, 3, winner, winner)
	if persisted == rev {
		t.Fatal("commit did not invalidate revision")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	h = Handler(e, fixtureRoot)
	restored, fresh := scheduleLimitView(t, h, versioned, 3, winner, winner)
	if restored != id || fresh == persisted {
		t.Fatal("restart changed plan identity or reused an edit revision")
	}
	post(scheduleLimitCommand(id, persisted, 0), 409)
	post(scheduleLimitCommand(id, fresh, 0), 200)
	scheduleLimitView(t, h, path, 3, 0, 3)
}

func raceScheduleLimit(t *testing.T, h http.Handler, id, revision string) int {
	t.Helper()
	type result struct{ limit, code int }
	ready, start, done := make(chan struct{}), make(chan struct{}), make(chan result, 2)
	for i, path := range []string{"/api/schedules", "/api/v1/schedules"} {
		go func() {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(scheduleLimitCommand(id, revision, i+1)))
			req.Header.Set("Authorization", "Bearer "+fixtureRoot)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			ready <- struct{}{}
			<-start
			h.ServeHTTP(w, req)
			done <- result{i + 1, w.Code}
		}()
	}
	<-ready
	<-ready
	close(start)
	a, b := <-done, <-done
	if b.code == 200 {
		a, b = b, a
	}
	if a.code != 200 || b.code != 409 {
		t.Fatal("expected a single winner", a, b)
	}
	return a.limit
}

func TestScheduleLimitHTTPNoGlobalCap(t *testing.T) {
	_, h, _ := accountServer(t, fixtureRoot)
	const create = `{"action":"create","repo":"demo/checkout","source":"todo","cron":"0 9 * * 1-5","enabled":false}`
	accountHTTP(t, h, fixtureRoot, "schedules", create, 200)
	id, rev := scheduleLimitView(t, h, "v1/schedules", 0, 0, 0)
	accountHTTP(t, h, fixtureRoot, "schedules", fmt.Sprintf(`{"action":"limit","id":%q,"revision":%q,"max_new_tasks":2}`, id, rev), 200)
	scheduleLimitView(t, h, "schedules", 0, 2, 2)
}
