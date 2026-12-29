package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRestoreReviewAPI(t *testing.T) {
	const nonce = "12345678901234567890123456789012"
	source := strings.Repeat("ab", 32)
	snapshot := `{"mode":"live","schema_version":7,"restore_source_schema":6,"paused":true,"restore_review":{"id":"` + nonce + `","source_sha256":"` + source + `","restored_at":"2026-06-21T13:00:07Z","webhooks":0,"interrupted_calls":0,"spent_usd":5.25}}`
	e, path := webhookServerSnapshot(t, []byte(snapshot))
	e.EnableWebhooks()
	const root = "fixture-root"
	h := Handler(e, root, webhookTestSecret)
	call := func(auth, route, body string, code int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "http://localhost/api/"+route, strings.NewReader(body))
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), nonce) {
			t.Fatalf("%s %s %d: %s", method, route, w.Code, w.Body.String())
		}
		if (route != "v1/restore-review" || auth != root) && strings.Contains(w.Body.String(), source) {
			t.Fatalf("private hash in %s", route)
		}
		return w.Body.String()
	}
	call("", "restore-review", "", 401)
	read := func() string {
		t.Helper()
		var status struct {
			Required bool
			ID       string
			Source   string  `json:"source_sha256"`
			Spent    float64 `json:"spent_usd"`
		}
		if err := json.Unmarshal([]byte(call(root, "v1/restore-review", "", 200)), &status); err != nil || !status.Required || len(status.ID) != 32 || status.Spent != 5.25 || status.Source != source {
			t.Fatalf("invalid restore info %+v", status)
		}
		return status.ID
	}
	id := read()
	ack := `{"id":"` + id + `","billing_checked":true,"github_checked":true,"queue_checked":true}`
	for _, role := range []string{"operator", "viewer", "approver"} {
		token, _, err := e.MintToken("test-"+role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, route := range []string{"restore-review", "v1/restore-review"} {
			call(token, route, "", 403)
			call(token, route, ack, 403)
		}
		for _, route := range []string{"v1/state", "state?view=summary"} {
			data := call(token, route, "", 200)
			if !strings.Contains(data, `"restore_required":true`) || strings.Contains(data, `"restore_review"`) {
				t.Fatal("private or missing indicator", role)
			}
		}
		if role == "operator" {
			call(token, "scan", "{}", 409)
			call(token, "sync", `{"id":"123"}`, 409)
			call(token, "pause", `{"paused":false}`, 409)
		}
		if role == "approver" {
			call(token, "decide", `{"decision":"approve"}`, 409)
		}
	}
	checkWebhook(t, h, signedWebhook(webhookTestBody), 503)
	call(root, "pause", `{"paused":false}`, 409)
	call(root, "restore-review", strings.Replace(ack, "true", "false", 1), 409)
	call(root, "restore-review", strings.Replace(ack, id, nonce, 1), 409)
	call(root, "restore-review", strings.Replace(ack, `"id":`, `"id":"abc","id":`, 1), 400)
	call(root, "restore-review", strings.Replace(ack, "true", `"true"`, 1), 400)
	call(root, "restore-review", strings.Replace(ack, "{", `{"extra":false,`, 1), 400)
	if read() != id {
		t.Fatal("rejected requests should not invalidate queue")
	}
	call(root, "v1/tasks", `{"repo":"demo/checkout","title":"small local task"}`, 200)
	call(root, "v1/restore-review", ack, 409)
	ack = strings.Replace(ack, id, read(), 1)
	call(root, "restore-review", ack, 200)
	call(root, "v1/restore-review", ack, 409)
	if strings.TrimSpace(call(root, "restore-review", "", 200)) != `{"required":false}` {
		t.Fatal("stale status")
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "restore_review") || !strings.Contains(string(raw), `"paused":true`) || strings.Count(string(raw), "restore.confirm") != 1 {
		t.Fatal("inconsistent disk after review")
	}
	checkWebhook(t, h, signedWebhook(webhookTestBody), 202)
	call(root, "pause", `{"paused":false}`, 200)
}
