package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestScheduleInterruptedCountsHTTP(t *testing.T) {
	const snapshot = `{"schema_version":10,"mode":"demo","paused":true,"tasks":[],
		"schedules":[{"id":"1234567890abcdef","repo":"demo/checkout","base":"main","source":"todo",
		"cron":"0 9 * * *","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z",
		"last_minute":"2026-01-01T09:00:00Z","last_status":"running",`
	for _, tc := range []struct {
		fields string
		added  float64
		known  any
	}{
		{`"last_added":0`, 0, nil},
		{`"last_added":0,"last_added_known":true`, 0, true},
		{`"last_added":1,"last_added_known":true`, 1, true},
	} {
		cfg := pilot.Defaults()
		cfg.Mode, cfg.Data = "demo", t.TempDir()
		data := []byte(snapshot + tc.fields + `}]}`)
		if err := os.WriteFile(filepath.Join(cfg.Data, "demo.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		// Reopen the recovered state to check both API versions and ensure
		// that saving a legacy placeholder zero never upgrades it to known.
		for _, path := range []string{"schedules", "v1/schedules"} {
			e, err := pilot.Open(cfg, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			body := accountHTTP(t, Handler(e, fixtureRoot), fixtureRoot, path, "", 200)
			e.Close()
			var board struct{ Schedules []map[string]any }
			if err := json.Unmarshal([]byte(body), &board); err != nil || len(board.Schedules) != 1 {
				t.Fatal(path, body, err)
			}
			s := board.Schedules[0]
			known, marked := s["last_added_known"]
			if s["last_status"] != "interrupted" || known != tc.known || marked != (tc.known != nil) ||
				s["last_added"] != tc.added || s["last_minute"] != "2026-01-01T09:00:00Z" {
				t.Fatal(path, tc.fields, s)
			}
		}
	}
}

func TestScheduleAPI(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Daily = 1
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "root-token")
	request := func(token, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/schedules", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%d wanted %d %s", w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	body := `{"action":"create","repo":"demo/checkout","source":"todo","cron":"0 9 * * 1-5","enabled":true}`
	request("", "", 401)
	for _, role := range []string{"viewer", "approver", "operator"} {
		raw, _, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		request(raw, "", 403)
		request(raw, body, 403)
	}
	request("root-token", `{"action":"create","command":"external"}`, 400)
	request("root-token", strings.Replace(body, "1-5", "1-99", 1), 409)
	request("root-token", strings.Replace(body, `,"enabled":true`, "", 1), 409)
	id := request("root-token", body, 200)
	if request("root-token", body, 200) != id {
		t.Fatal("duplicate creation was not idempotent")
	}
	var board pilot.ScheduleBoard
	if err := json.Unmarshal([]byte(request("root-token", "", 200)), &board); err != nil || len(board.Schedules) != 1 || board.Schedules[0].Next.IsZero() || !board.Schedules[0].Available {
		t.Fatal(board, err)
	}
	if strings.Contains(request("root-token", "", 200), `"last_minute"`) {
		t.Fatal("unexpected last run")
	}
	s := board.Schedules[0]
	if board.Remaining != 1 || len(board.QuotaDay) != 10 {
		t.Fatal("missing daily availability", board)
	}
	if err := e.Create("demo/checkout", "占用最后一个名额", ""); err != nil {
		t.Fatal(err)
	}
	var full map[string]any
	if err := json.Unmarshal([]byte(request("root-token", "", 200)), &full); err != nil ||
		full["remaining"] != float64(0) || full["quota_day"] != board.QuotaDay {
		t.Fatal("zero availability was omitted or incorrect", full, err)
	}
	if raw, err := e.View(); err != nil || strings.Contains(string(raw), s.ID) {
		t.Fatal("private schedule leaked to viewer", err)
	}
	for _, action := range []string{"disable", "enable", "remove"} {
		request("root-token", `{"action":"`+action+`","id":"`+s.ID+`"}`, 200)
		if action == "disable" && strings.Contains(request("root-token", "", 200), `"next_run"`) {
			t.Fatal("disabled plan still due")
		}
	}
	if len(e.ScheduleBoard().Schedules) != 0 {
		t.Fatal("remove did not persist")
	}
	_, audit := e.AccessList()
	found := false
	for _, event := range audit {
		if event.Action == "schedules" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing admin schedule audit")
	}
}
