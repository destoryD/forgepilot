package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestBulkTasksAPI(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	if err = e.Create("demo/private", "hidden", ""); err != nil {
		t.Fatal(err)
	}
	op, actor, err := e.MintForRepos("ops", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	viewer, _, err := e.MintToken("read", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	approver, _, err := e.MintToken("approve", "approver", 1)
	if err != nil {
		t.Fatal(err)
	}
	post := func(key, path, body string, status int) pilot.BulkTaskResult {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("X-API-Version") != "1" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("wrong HTTP result %s: %d, wanted %d", path, w.Code, status)
		}
		raw := w.Body.String()
		for _, secret := range []string{op, "secret-key-000001", "hidden", "demo/private", "sensitive description"} {
			if strings.Contains(raw, secret) {
				t.Fatal("request or restricted content disclosed")
			}
		}
		if status != 200 {
			var out map[string]string
			if json.Unmarshal(w.Body.Bytes(), &out) != nil || out["error"] == "" || out["code"] != errorCode(status) || out["request_id"] != w.Header().Get("X-Request-ID") {
				t.Fatal("non-standard error payload")
			}
			return pilot.BulkTaskResult{}
		}
		var out pilot.BulkTaskResult
		if json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal("bad result")
		}
		return out
	}
	const (
		bulk    = "tasks/bulk"
		preview = "v1/tasks/bulk/preview"
		items   = `"items":[{"repo":"demo/checkout","title":"first","description":"sensitive description","labels":["QA"],"priority":true}]`
		body    = `{"idempotency_key":"secret-key-000001",` + items + `}`
		mixed   = `{"idempotency_key":"secret-key-000001","items":[{"repo":"demo/checkout","title":"first"},{"repo":"demo/private","title":"hidden"}]}`
	)
	_, before := e.AccessList()
	for _, path := range []string{bulk, preview} {
		post(viewer, path, body, 403)
		post(approver, path, body, 403)
		post(op, path, mixed, 403)
		post(op, path, `{"items":[{"repo":"demo/checkout","title":"x","source":"goal"}]}`, 400)
		post(op, path, `{"items":[{"repo":"demo/checkout","title":"x","Title":"y"}]}`, 400)
		post(op, path, strings.Repeat(" ", 128<<10)+body, 413)
	}
	post(op, bulk, "{"+items+"}", 400)
	post(op, bulk, strings.Replace(body, "secret-key-000001", "bad", 1), 400)
	v := post(op, preview, "{"+items+"}", 200)
	if !v.Ready || len(v.PreviewID) != 64 || v.Creatable != 1 || v.Created != 0 || v.Items[0].Status != "ready" {
		t.Fatal(v)
	}
	post(op, bulk, `{"preview_id":"outdated",`+body[1:], 409)
	_, audit := e.AccessList()
	if len(audit) != len(before) {
		t.Fatal("denied, invalid or preview wrote audit")
	}
	commit := `{"preview_id":"` + v.PreviewID + `",` + body[1:]
	r := post(op, bulk, commit, 200)
	if r.Created != 1 || r.Replayed || r.Items[0].TaskID == "" || r.Items[0].Status != "created" {
		t.Fatal(r)
	}
	replay := post(op, "v1/"+bulk, commit, 200)
	if !replay.Replayed || replay.BatchID != r.BatchID || replay.Items[0].TaskID != r.Items[0].TaskID {
		t.Fatal(replay)
	}
	post(op, bulk, mixed, 403)
	post(op, bulk, strings.Replace(body, "first", "other", 1), 409)
	post(op, bulk, strings.Replace(body, "secret-key-000001", "new-batch-key-0001", 1), 409)
	_, audit = e.AccessList()
	if len(audit) != len(before)+1 || audit[0].Actor != actor.ID || audit[0].Target != r.BatchID || audit[0].Action != "tasks.bulk" {
		t.Fatal("missing or repeated scoped audit")
	}
	// The same key in a distinct actor's namespace has no matching receipt.
	root := post("admin", bulk, strings.Replace(body, "first", "another", 1), 200)
	if root.Replayed || root.BatchID == r.BatchID {
		t.Fatal("shared actor namespace")
	}
	if err = e.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	post(op, bulk, commit, 401)
	// A revoke between HTTP authentication and the queue lock must also
	// prevent disclosure of a stored success.
	var p pilot.BulkTaskRequest
	if json.Unmarshal([]byte(commit), &p) != nil {
		t.Fatal("invalid fixture")
	}
	if _, err = e.BulkTasks(actor, p, false); err != pilot.ErrBulkForbidden {
		t.Fatal("revocation race", err)
	}
}
