package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestAccessAuthorization(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const root = "fixture-admin-token"
	h := Handler(e, root)
	call := func(token, path, body string, code int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s returned %d, expected %d", method, path, w.Code, code)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Error("cache policy")
		}
		return w.Body.String()
	}
	if !strings.Contains(call(root, "access/me", "", 200), `"role":"admin"`) {
		t.Fatal("root identity")
	}
	call("", "access/me", "", 401)
	call(root, "access/tokens", `{"name":"x","role":"admin","days":12}`, 409)
	call(root, "access/tokens", `{"name":"fixture-admin-token","role":"operator","days":1}`, 400)
	call(root, "access/tokens", `{"name":"x","role":"operator","days":1,"api_key":"bad"}`, 400)
	type issued struct {
		Token string            `json:"token"`
		Entry pilot.AccessEntry `json:"entry"`
	}
	tokens := map[string]issued{}
	for _, role := range []string{"viewer", "operator", "approver"} {
		var result issued
		data := call(root, "access/tokens", `{"name":"QA-ONLY-ROLE","role":"`+role+`","days":1}`, 200)
		if json.Unmarshal([]byte(data), &result) != nil || result.Entry.ID == "" || result.Entry.Role != role || result.Token == "" || strings.Contains(data, "digest") {
			t.Fatal("issuer returned invalid response")
		}
		tokens[role] = result
		call(result.Token, "v1/access/me", "", 200)
		call(result.Token, "v1/access", "", 403)
		call(result.Token, "v1/settings", "{}", 403)
		call(result.Token, "v1/schedules", "", 403)
		call(result.Token, "v1/schedules", "{}", 403)
		who := call(result.Token, "access/me", "", 200)
		if strings.Contains(who, result.Token) || !strings.Contains(who, `"role":"`+role+`"`) || !strings.Contains(who, `"expires_at"`) {
			t.Error("identity disclosure or mismatch")
		}
		for _, path := range []string{"state", "metrics", "goals"} {
			view := call(result.Token, path, "", 200)
			if strings.Contains(view, "QA-ONLY-ROLE") || strings.Contains(view, result.Entry.ID) || strings.Contains(view, result.Token) {
				t.Fatal("leaked registry")
			}
		}
		for _, path := range []string{"settings", "settings/versions/a", "access", "access/tokens", "future/private"} {
			call(result.Token, path, "", 403)
		}
		for _, path := range []string{"settings", "models", "diagnostics", "config/validate", "access/tokens", "access/tokens/" + result.Entry.ID + "/revoke", "knowledge", "tasks/abc/novel", "future/private"} {
			call(result.Token, path, "{}", 403)
		}
	}
	_, audit := e.AccessList()
	if len(audit) != 3 {
		t.Fatal("read or denied traffic rewrote state")
	}
	for _, role := range []string{"viewer", "approver"} {
		for _, path := range []string{"tasks", "tasks/some/retry", "pause", "scan", "sync", "batch", "goals"} {
			call(tokens[role].Token, path, "{}", 403)
		}
		call(tokens[role].Token, "knowledge?repo=demo%2Fcheckout", "", 403)
	}
	call(tokens["viewer"].Token, "decide", "{}", 403)
	op := tokens["operator"].Token
	call(op, "decide", "{}", 403)
	call(op, "knowledge?repo=demo%2Fcheckout", "", 200)
	call(op, "pause", `{"paused":true}`, 200)
	call(op, "tasks", `{"repo":"demo/checkout","title":"private-test-input"}`, 200)
	call(op, "tasks/missing/cancel", "{}", 409)
	call(tokens["approver"].Token, "decide", "{}", 409)
	listing := call(root, "access", "", 200)
	for _, secret := range []string{root, op, tokens["approver"].Token, tokens["viewer"].Token, "private-test-input", "digest"} {
		if strings.Contains(listing, secret) {
			t.Fatal("registry contained a secret or task input")
		}
	}
	for _, action := range []string{"tasks", "tasks.cancel", "decide", "pause", "token.create"} {
		if !strings.Contains(listing, `"action":"`+action+`"`) {
			t.Error("missing accepted write", action)
		}
	}
	path := "access/tokens/" + tokens["operator"].Entry.ID + "/revoke"
	call(root, path, "{}", 200)
	call(root, path, "{}", 200)
	call(op, "state", "", 401)
	call(op, "pause", `{"paused":false}`, 401)
	if !strings.Contains(call(root, "state", "", 200), `"paused":true`) {
		t.Error("revoked token wrote to state")
	}
	r := httptest.NewRequest("GET", "/api/state", nil)
	r.Header.Add("Authorization", "Bearer "+root)
	r.Header.Add("Authorization", "Bearer "+op)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Error("ambiguous authentication")
	}
	h = Handler(e, "")
	call(tokens["viewer"].Token, "access/me", "", 401)
	if !strings.Contains(call("", "access/me", "", 200), `"managed":false`) {
		t.Fatal("local identity")
	}
	call("", "access/tokens", `{"name":"qa","role":"viewer","days":10}`, 409)
}
