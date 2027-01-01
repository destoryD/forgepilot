package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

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
