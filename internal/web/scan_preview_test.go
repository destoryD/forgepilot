package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

func postScanPreview(t *testing.T, h http.Handler, key, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-API-Version") != "1" {
		t.Fatalf("%s returned %d, want %d", path, w.Code, want)
	}
	for _, forbidden := range []string{"fp1_", "demo/private", "confidential", "https://", "private-body"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatal("preview leaked request, issue body or remote diagnostics")
		}
	}
	if want != 200 {
		var result map[string]string
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 3 || result["code"] != errorCode(want) ||
			result["error"] == "" || result["request_id"] == "" || result["request_id"] != w.Header().Get("X-Request-ID") {
			t.Fatal("unexpected preview error envelope")
		}
	}
	return w
}

// Preview may append the authorization audit event. Every other persisted
// field, including the last real scan, task queue and spend, must stay intact.
func scanPreviewState(t *testing.T, cfg pilot.Config) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(cfg.Data, cfg.Mode+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	delete(state, "access")
	return state
}

func TestScanPreviewHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data, cfg.Workflow = t.TempDir(), &pilot.Workflow{ScanLimit: 1}
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"checkout/"}},
		pilot.Repo{Name: "demo/off", Base: "main", Paths: []string{"checkout/"}})
	cfg.Disabled = []string{"demo/off"}
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	const (
		repo = "demo/checkout"
		path = "scan/preview"
		body = `{"repo":"demo/checkout"}`
	)
	if n, err := e.ScanRepository(t.Context(), "todo", repo); n != 1 || err != nil {
		t.Fatal("could not prepare one duplicate", n, err)
	}
	op, actor, err := e.MintForRepos("ops", "operator", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"viewer", "approver"} {
		key, _, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		postScanPreview(t, h, key, path, body, 403)
	}
	_, before := e.AccessList()
	for _, endpoint := range []string{path, "v1/" + path} {
		postScanPreview(t, h, "", endpoint, body, 401)
		for _, data := range []string{`{}`, `{"repo":"demo/private"}`, `{"repo":"Demo/checkout"}`, `{"repo":"demo/unknown"}`} {
			postScanPreview(t, h, op, endpoint, data, 403)
		}
		for _, data := range []string{`{"repo":"demo/checkout","Repo":"demo/private"}`, `{"repo":"demo/checkout","other":true}`, `{"repo":"demo/checkout","source":3}`} {
			postScanPreview(t, h, op, endpoint, data, 400)
		}
		postScanPreview(t, h, op, endpoint, strings.Repeat(" ", 128<<10)+body, 413)
	}
	if _, audit := e.AccessList(); len(audit) != len(before) {
		t.Fatal("rejected targets were audited as authorized")
	}
	state, revision := scanPreviewState(t, cfg), e.Settings(true).Revision
	all := postScanPreview(t, h, op, "v1/"+path, body, 200)
	var result pilot.ScanPreview
	if json.Unmarshal(all.Body.Bytes(), &result) != nil || result.Mode != "demo" || result.Repo != repo ||
		len(result.Items) != 3 || result.Eligible != 1 || result.Limited != 1 || result.Duplicates != 1 ||
		result.ScanLimit != 1 || result.Truncated || result.Remaining != cfg.Daily-1 {
		t.Fatalf("incorrect preview: %s", all.Body.String())
	}
	one := postScanPreview(t, h, "admin", path, `{"repo":"demo/checkout","source":"todo"}`, 200)
	if json.Unmarshal(one.Body.Bytes(), &result) != nil || result.Source != "todo" || len(result.Items) != 1 ||
		result.Items[0].Source != "todo" || result.Items[0].Status != "duplicate" || result.Items[0].Title == "" {
		t.Fatal("scanner filter ignored or duplicate enqueued")
	}
	_, audit := e.AccessList()
	if len(audit) != len(before)+2 || audit[0].Actor != "root" || audit[1].Actor != actor.ID ||
		audit[0].Action != "scan.preview" || audit[1].Action != "scan.preview" || audit[1].Target != "" {
		t.Fatal("missing, duplicate or misleading preview audit")
	}
	postScanPreview(t, h, "admin", path, `{}`, 400)
	postScanPreview(t, h, "admin", path+"?repo=demo/private", body, 400)
	postScanPreview(t, h, "admin", path, `{"repo":"demo/unknown"}`, 409)
	postScanPreview(t, h, "admin", path, `{"repo":"demo/off"}`, 409)
	postScanPreview(t, h, op, path, `{"repo":"demo/checkout","source":"confidential"}`, 409)
	if e.Settings(true).Revision != revision || !reflect.DeepEqual(state, scanPreviewState(t, cfg)) {
		t.Fatal("preview changed non-audit state or configuration revision")
	}
}

func TestScanPreviewRestoreLock(t *testing.T) {
	snapshot := `{"mode":"live","schema_version":10,"paused":true,"restore_review":{"id":"12345678901234567890123456789012","source_sha256":"` + strings.Repeat("ab", 32) + `","restored_at":"2026-06-21T13:00:07Z","webhooks":0,"interrupted_calls":0,"spent_usd":0}}`
	e, _ := webhookServerSnapshot(t, []byte(snapshot))
	w := postScanPreview(t, Handler(e, "admin"), "admin", "scan/preview", `{"repo":"demo/checkout"}`, 409)
	if !strings.Contains(w.Body.String(), pilot.ErrRestoreRequired.Error()) {
		t.Fatal("restore lock must reject before contacting the forge")
	}
}

func TestScanPreviewRequestLimit(t *testing.T) {
	e, _ := webhookServer(t)
	h := Handler(e, "admin")
	op, _, err := e.MintForRepos("ops", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise both aliases without performing any GitHub reads.
	for i := range 120 {
		path := []string{"scan/preview", "v1/scan/preview"}[i%2]
		postScanPreview(t, h, op, path, `{}`, 403)
	}
	w := postScanPreview(t, h, op, "v1/scan/preview", `{"repo":"demo/checkout"}`, 429)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing request cooldown")
	}
}

// Only the issue list is available. Any attempt to publish, run a model or
// read a second source fails immediately, with no network transport.
type previewIssueReader struct {
	pilot.Forge
	pilot.Models
	read func(context.Context, string, string) ([]forge.Issue, error)
}

func (f previewIssueReader) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	return f.read(ctx, repo, label)
}

func TestScanPreviewLiveHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://example.invalid/v1", "mock"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}}}
	cfg.Workflow = &pilot.Workflow{ScanTimeout: 7}
	var during func()
	var readErr error
	reads := 0
	client := previewIssueReader{read: func(ctx context.Context, repo, label string) ([]forge.Issue, error) {
		reads++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 7*time.Second || ctx.Value(actorContext{}) == nil || repo != cfg.Repos[0].Name || label != cfg.Label {
			t.Fatal("lost HTTP context, scan timeout or target")
		}
		if during != nil {
			during()
		}
		issues := make([]forge.Issue, 101)
		for i := range issues {
			issues[i] = forge.Issue{Number: i + 1, Title: "candidate title", Body: "private-body"}
		}
		return issues, readErr
	}}
	e, err := pilot.Open(cfg, client, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("preview started a test command")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	token, actor, err := e.MintToken("ops", "operator", 1)
	if err != nil {
		t.Fatal(err)
	}
	before := scanPreviewState(t, cfg)
	const body = `{"repo":"demo/checkout","source":"issue"}`
	check := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		w := postScanPreview(t, h, token, "v1/scan/preview", body, status)
		if status != 200 && strings.Contains(w.Body.String(), "candidate title") {
			t.Fatal("partial or revoked result escaped")
		}
		return w
	}
	w := check(200)
	var result pilot.ScanPreview
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Mode != "live" || !result.Truncated ||
		len(result.Items) != 100 || result.Eligible != cfg.Daily || result.Limited != 101-cfg.Daily ||
		result.Items[0].IssueNumber != 1 || result.Items[99].Status != "limit" {
		t.Fatal("invalid issue preview totals or display limit")
	}
	private := errors.New("confidential URL https://example.invalid/source")
	for _, failure := range []error{private, errors.Join(private, context.DeadlineExceeded), errors.Join(private, context.Canceled)} {
		readErr = failure
		check(409)
	}
	readErr = errors.Join(private, &forge.RateLimitError{RetryAt: time.Now().Add(time.Minute)})
	if seconds, err := strconv.Atoi(check(429).Header().Get("Retry-After")); err != nil || seconds <= 0 || seconds > 60 {
		t.Fatal("missing or invalid GitHub retry delay")
	}
	readErr = nil
	// A client disconnect can race a successful GitHub response.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	during = cancel
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/scan/preview", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "取消") || strings.Contains(w.Body.String(), "candidate title") {
		t.Fatal("request cancellation lost during discovery")
	}
	during = func() {
		if err := e.RevokeToken(actor.ID); err != nil {
			t.Fatal(err)
		}
	}
	check(401)
	check(401)
	if reads != 7 || !reflect.DeepEqual(before, scanPreviewState(t, cfg)) {
		t.Fatal("unexpected remote reads or non-audit state changes")
	}
}
