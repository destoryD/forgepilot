package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestGoalsAPI(t *testing.T) {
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
	h := Handler(e, "admin")
	const payload = `{"repo":"demo/checkout","title":"结算","steps":[{"title":"接口","priority":true},{"title":"验证","depends_on":[1]}]}`
	request := func(token, body string, code int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/goals", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("got %d, wanted %d: %s", w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}
	request("", "", 401)
	request("", payload, 401)
	for _, role := range []string{"viewer", "approver", "operator"} {
		token, _, err := e.MintToken(role, role, 7)
		if err != nil {
			t.Fatal(err)
		}
		request(token, "", 200)
		if role == "operator" {
			request(token, `{"steps":[],"id":"forged"}`, 400)
			request(token, strings.Replace(payload, "[1]", "[2]", 1), 409)
			response := request(token, payload, 200)
			if !strings.Contains(response, `"created":true`) {
				t.Fatal(response)
			}
		} else {
			request(token, payload, 403)
		}
	}
	if response := request("admin", payload, 200); !strings.Contains(response, `"created":false`) {
		t.Fatal(response)
	}
	raw := request("admin", "", 200)
	var board pilot.GoalBoard
	if err := json.Unmarshal([]byte(raw), &board); err != nil || len(board.Goals) != 1 || board.Goals[0].Waiting != 1 || len(board.Goals[0].Steps) != 2 || board.Remaining != cfg.Daily-2 {
		t.Fatal(raw, err)
	}
	for _, s := range []string{`"pending"`, `"access"`, `"settings"`, `"diff"`} {
		if strings.Contains(raw, s) {
			t.Fatalf("leaked %s", s)
		}
	}
}
