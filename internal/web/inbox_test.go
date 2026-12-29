package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestInboxRoutes(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.Pause(true); err != nil {
		t.Fatal(err)
	}
	const root = "inbox-fixture"
	handler := Handler(e, root)
	call := func(token, path, body string, want int) string {
		t.Helper()
		verb := http.MethodGet
		if body != "" {
			verb = http.MethodPost
		}
		req := httptest.NewRequest(verb, "http://localhost/api/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s got %d want %d", verb, path, w.Code, want)
		}
		return w.Body.String()
	}
	var state struct {
		Events []pilot.InboxEvent `json:"inbox_events"`
	}
	raw := call(root, "state", "", 200)
	if err = json.Unmarshal([]byte(raw), &state); err != nil || len(state.Events) != 1 || state.Events[0].Kind != "paused" {
		t.Fatal("missing public notification")
	}
	call("", "inbox", "", 401)
	call("", "inbox", `{"action":"reset"}`, 401)
	call(root, "inbox", `{"action":"mute","kind":"paused","actor":"root"}`, 400)
	call(root, "inbox", `{"action":"read","ids":["stale"]}`, 409)
	call(root, "inbox", `{"action":"mute","kind":"not_implemented"}`, 409)
	const empty = `{"muted":[],"read":[]}`
	for _, role := range []string{"viewer", "approver", "operator"} {
		token, entry, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(call(token, "inbox", "", 200)) != empty {
			t.Fatal("unexpected initial preferences")
		}
		call(token, "v1/inbox", `{"action":"mute","kind":"pr_open"}`, 200)
		change := `{"action":"read","ids":["` + state.Events[0].ID + `"]}`
		got := call(token, "inbox", change, 200)
		if !strings.Contains(got, "pr_open") || !strings.Contains(got, state.Events[0].ID) {
			t.Fatal("preferences ignored")
		}
		tag, _ := e.Changes()
		call(token, "inbox", change, 200)
		if call(token, "inbox", "", 200) != got || strings.TrimSpace(call(root, "inbox", "", 200)) != empty {
			t.Fatal("preferences crossed accounts")
		}
		if next, _ := e.Changes(); next != tag {
			t.Fatal("idempotent requests triggered dashboard events")
		}
		shared := call(root, "state", "", 200)
		for _, private := range []string{`"muted"`, `"read"`, `"inbox":`, token, entry.ID} {
			if strings.Contains(shared, private) {
				t.Fatal("leaked inbox owner or state")
			}
		}
		call(token, "inbox", `{"action":"unread","ids":["`+state.Events[0].ID+`"]}`, 200)
		if strings.TrimSpace(call(token, "inbox", `{"action":"unmute","kind":"pr_open"}`, 200)) != empty {
			t.Fatal("unread / unmute failed")
		}
		call(token, "inbox", change, 200)
		if strings.TrimSpace(call(token, "inbox", `{"action":"reset"}`, 200)) != empty {
			t.Fatal("reset failed")
		}
		if err = e.RevokeToken(entry.ID); err != nil {
			t.Fatal(err)
		}
		call(token, "inbox", "", 401)
		call(token, "inbox", change, 401)
	}
}
