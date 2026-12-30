package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

const selectionKey = "sample-choice-000001"

func scanChoice(v pilot.ScanPreview, rows ...int) string {
	indices, _ := json.Marshal(rows)
	return fmt.Sprintf(`{"repo":%q,"source":%q,"preview_id":%q,"indices":%s,"idempotency_key":%q}`, v.Repo, v.Source, v.PreviewID, indices, selectionKey)
}

func selectionPreview(t *testing.T, h http.Handler, key, body string) pilot.ScanPreview {
	t.Helper()
	w := postScanPreview(t, h, key, "v1/scan/preview", body, 200)
	var v pilot.ScanPreview
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(v.PreviewID) ||
		strings.Count(w.Body.String(), `"selectable":`) != len(v.Items) {
		t.Fatal("preview missing its digest or explicit row flags")
	}
	return v
}

func TestScanSelectedHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data, cfg.Workflow = t.TempDir(), &pilot.Workflow{ScanLimit: 1}
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"checkout/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const repo, path = "demo/checkout", "scan/selected"
	if n, err := e.ScanRepository(t.Context(), "todo", repo); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	op, actor, err := e.MintForRepos("ops", "operator", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(e, "admin")
	v := selectionPreview(t, h, op, `{"repo":"demo/checkout"}`)
	rows := map[string]int{}
	for i, item := range v.Items {
		if item.Selectable != (item.Status == "eligible") {
			t.Fatalf("unexpected flag on %s", item.Status)
		}
		rows[item.Status] = i + 1
	}
	if rows["eligible"] == 0 || rows["duplicate"] == 0 || rows["limit"] == 0 {
		t.Fatal("expected one row of each status")
	}
	body := scanChoice(v, rows["eligible"])
	indices := fmt.Sprintf(`"indices":[%d]`, rows["eligible"])
	for _, role := range []string{"viewer", "approver"} {
		key, _, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		postScanPreview(t, h, key, path, body, 403)
	}
	_, before := e.AccessList()
	state := scanPreviewState(t, cfg)
	// The original actor also belongs to the preview. A different caller
	// cannot use it even with a broader grant on the same repository.
	postScanPreview(t, h, "admin", path, body, 409)
	for _, route := range []string{path, "v1/" + path} {
		postScanPreview(t, h, "", route, body, 401)
		postScanPreview(t, h, op, route, strings.Replace(body, repo, "demo/private", 1), 403)
		postScanPreview(t, h, op, route+"?repo=demo/private", body, 400)
		postScanPreview(t, h, op, route+"?", body, 400)
		postScanPreview(t, h, op, route, strings.Repeat(" ", 128<<10)+body, 413)
		for _, invalid := range []string{
			"null", body + "{}", `{"other":true,` + body[1:], `{"Repo":"demo/private",` + body[1:],
			strings.Replace(body, `"repo"`, `"Repo"`, 1),
			strings.Replace(body, `"source":""`, `"source":null`, 1),
			strings.Replace(body, `"indices":`, `"indices":[], "indices":`, 1),
			strings.Replace(body, indices, `"indices":[null]`, 1),
			strings.Replace(body, indices, `"indices":[1.0]`, 1),
			strings.Replace(body, indices, `"indices":["1"]`, 1),
			strings.Replace(body, selectionKey, "short", 1),
			strings.Replace(body, v.PreviewID, strings.Repeat("g", 64), 1),
			scanChoice(v), scanChoice(v, 0), scanChoice(v, -1), scanChoice(v, 101),
			scanChoice(v, 1, 1), scanChoice(v, make([]int, 101)...),
		} {
			postScanPreview(t, h, op, route, invalid, 400)
		}
		for _, row := range []int{rows["duplicate"], rows["limit"]} {
			postScanPreview(t, h, op, route, scanChoice(v, row), 409)
		}
	}
	if _, audit := e.AccessList(); len(audit) != len(before) || !reflect.DeepEqual(state, scanPreviewState(t, cfg)) {
		t.Fatal("denied or malformed selection modified the volume")
	}
	selectOnce := func(h http.Handler, route string) pilot.ScanSelectionResult {
		t.Helper()
		w := postScanPreview(t, h, op, route, body, 200)
		var res pilot.ScanSelectionResult
		if json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Created != 1 || len(res.TaskIDs) != 1 ||
			res.BatchID == "" || res.TaskIDs[0] == "" || strings.Contains(w.Body.String(), selectionKey) {
			t.Fatal("invalid selection receipt")
		}
		return res
	}
	created := selectOnce(h, path)
	if created.Replayed {
		t.Fatal("initial request reported as a replay")
	}
	var tasks []pilot.Task
	if json.Unmarshal(scanPreviewState(t, cfg)["tasks"], &tasks) != nil || len(tasks) != 2 ||
		tasks[0].ID != created.TaskIDs[0] || tasks[0].Source != v.Items[rows["eligible"]-1].Source || tasks[0].Status != "queued" {
		t.Fatal("selection did not create exactly the chosen task")
	}
	checkReplay := func(e *pilot.Engine, h http.Handler) {
		t.Helper()
		got := selectOnce(h, "v1/"+path)
		if !got.Replayed || got.BatchID != created.BatchID || !reflect.DeepEqual(got.TaskIDs, created.TaskIDs) {
			t.Fatal("receipt changed during replay")
		}
		_, audit := e.AccessList()
		if len(audit) != len(before)+1 || audit[0].Actor != actor.ID || audit[0].Action != "scan.selected" || audit[0].Target != created.BatchID {
			t.Fatal("selection and audit were not committed exactly once")
		}
	}
	postScanPreview(t, h, op, path, scanChoice(v, rows["limit"]), 409)
	postScanPreview(t, h, op, path, strings.Replace(body, selectionKey, selectionKey+"2", 1), 409)
	checkReplay(e, h)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	h = Handler(restored, "admin")
	checkReplay(restored, h)
	var patch pilot.SettingsPatch
	if err := json.Unmarshal([]byte(`{"disabled_repos":["demo/checkout"]}`), &patch.Values); err != nil {
		t.Fatal(err)
	}
	patch.Revision = restored.Settings(true).Revision
	if err := restored.UpdateSettings(patch); err != nil {
		t.Fatal(err)
	}
	w := postScanPreview(t, h, op, path, body, 503)
	if strings.Contains(w.Body.String(), created.BatchID) || strings.Contains(w.Body.String(), created.TaskIDs[0]) {
		t.Fatal("disabled repository's cached receipt leaked")
	}
	if err := restored.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	postScanPreview(t, Handler(restored, "admin"), op, path, body, 401)
}

func TestScanSelectedLiveHTTP(t *testing.T) {
	const repo = "demo/checkout"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://example.invalid/v1", "mock"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}}}
	issues := []forge.Issue{
		{Number: 70, Title: "fix boundary", Body: "private-body"},
		{Number: 75, Title: "token=confidential", Body: "hidden candidate"},
		{Number: 80, Title: "repair docs"},
	}
	var during func()
	var readErr error
	reads := 0
	client := previewIssueReader{read: func(ctx context.Context, target, label string) ([]forge.Issue, error) {
		reads++
		if ctx.Value(actorContext{}) == nil || target != repo || label != cfg.Label {
			t.Fatal("scan lost request context or used wrong repository")
		}
		if during != nil {
			during()
		}
		return issues, readErr
	}}
	e, err := pilot.Open(cfg, client, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("selecting tasks invoked sandbox")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	const preview = `{"repo":"demo/checkout","source":"issue"}`
	const path = "scan/selected"
	key, actor, err := e.MintForRepos("jobs", "operator", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	v := selectionPreview(t, h, key, preview)
	if len(v.Items) != 3 || !v.Items[0].Selectable || v.Items[1].Selectable || !v.Items[2].Selectable {
		t.Fatal("hidden candidate must not be selectable")
	}
	body := scanChoice(v, 1, 3)
	before := scanPreviewState(t, cfg)
	postScanPreview(t, h, key, path, scanChoice(v, 1, 2), 409)
	issues[0].Body = "edited after preview"
	postScanPreview(t, h, key, path, body, 409)
	issues[0].Body = "private-body"
	private := errors.New("confidential URL https://example.invalid/source")
	for _, err := range []error{private, context.Canceled, context.DeadlineExceeded} {
		readErr = errors.Join(private, err)
		postScanPreview(t, h, key, path, body, 409)
	}
	readErr = errors.Join(private, &forge.RateLimitError{RetryAt: time.Now().Add(time.Minute)})
	w := postScanPreview(t, h, key, "v1/"+path, body, 429)
	if n, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || n < 1 || n > 60 {
		t.Fatal("selection did not preserve GitHub cooldown")
	}
	readErr = nil
	during = func() {
		if err := e.RevokeToken(actor.ID); err != nil {
			t.Fatal(err)
		}
	}
	postScanPreview(t, h, key, path, body, 401)
	during = nil

	// The actor ID is shared between sessions. A different valid session
	// must not make a logged-out request appear current after a slow read.
	const password = "staged fixture river lantern 42"
	code, account, err := e.InviteAccount(pilot.AccountInput{
		Username: "scan-operator", Name: "Discovery", Role: "operator", Repositories: &[]string{repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ActivateAccount(code, password); err != nil {
		t.Fatal(err)
	}
	session, accountActor, err := e.LoginAccount(account.Username, password)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := e.LoginAccount(account.Username, password)
	if err != nil {
		t.Fatal(err)
	}
	v = selectionPreview(t, h, session, preview)
	during = func() {
		if err := e.LogoutAccount(accountActor, false); err != nil {
			t.Fatal(err)
		}
	}
	postScanPreview(t, h, session, path, scanChoice(v, 1), 401)
	during = nil
	if _, valid := e.AuthenticateToken(second); !valid || !reflect.DeepEqual(before, scanPreviewState(t, cfg)) {
		t.Fatal("a failed or revoked selection changed the queue or affected another session")
	}
	_, audit := e.AccessList()
	for _, event := range audit {
		if event.Action == "scan.selected" {
			t.Fatal("failed request generated a success audit")
		}
	}

	// The committed key must be replayable even if GitHub later fails.
	v = selectionPreview(t, h, "admin", preview)
	body = scanChoice(v, 1, 3)
	beforeReads := reads
	during = func() {
		during = nil
		// A retry while the first submit is reading GitHub must preserve
		// the selection. The read-only preview keeps its existing 409.
		for _, route := range []string{path, "v1/" + path} {
			busy := postScanPreview(t, h, "admin", route, body, 429)
			if busy.Header().Get("Retry-After") != "2" || !strings.Contains(busy.Body.String(), pilot.ErrScanBusy.Error()) {
				t.Fatal("busy submission lacked its fixed retry delay")
			}
		}
		busy := postScanPreview(t, h, "admin", "scan/preview", preview, 409)
		if busy.Header().Get("Retry-After") != "" || !strings.Contains(busy.Body.String(), pilot.ErrScanBusy.Error()) {
			t.Fatal("preview busy response changed")
		}
	}
	w = postScanPreview(t, h, "admin", "v1/"+path, body, 200)
	var created, replayed pilot.ScanSelectionResult
	if json.Unmarshal(w.Body.Bytes(), &created) != nil || created.Created != 2 || len(created.TaskIDs) != 2 || created.Replayed {
		t.Fatal("wrong selected count or identifiers")
	}
	readErr = private
	w = postScanPreview(t, h, "admin", path, scanChoice(v, 3, 1), 200)
	if json.Unmarshal(w.Body.Bytes(), &replayed) != nil || !replayed.Replayed || replayed.Created != 2 ||
		replayed.BatchID != created.BatchID || !reflect.DeepEqual(created.TaskIDs, replayed.TaskIDs) || reads != beforeReads+1 {
		t.Fatal("replay contacted GitHub or replaced the receipt")
	}
	_, after := e.AccessList()
	if len(after) != len(audit)+3 || after[0].Action != "scan.selected" || after[0].Actor != "root" || after[0].Target != created.BatchID ||
		after[1].Action != "scan.preview" || after[2].Action != "scan.preview" {
		t.Fatal("root selection did not produce exactly one commit audit")
	}
}

func TestScanSelectedRestoreLock(t *testing.T) {
	snapshot := `{"mode":"live","schema_version":10,"paused":true,"restore_review":{"id":"12345678901234567890123456789012","source_sha256":"` + strings.Repeat("ab", 32) + `","restored_at":"2026-06-21T13:00:07Z","webhooks":0,"interrupted_calls":0,"spent_usd":0}}`
	e, _ := webhookServerSnapshot(t, []byte(snapshot))
	v := pilot.ScanPreview{Repo: "demo/checkout", Source: "issue", PreviewID: strings.Repeat("a", 64)}
	w := postScanPreview(t, Handler(e, "admin"), "admin", "v1/scan/selected", scanChoice(v, 1), 409)
	if !strings.Contains(w.Body.String(), pilot.ErrRestoreRequired.Error()) {
		t.Fatal("restore must block selection before discovery")
	}
}

func TestScanSelectedStorageFailureHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	key, _, err := e.MintForRepos("ops", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(e, "admin")
	v := selectionPreview(t, h, key, `{"repo":"demo/checkout","source":"todo"}`)
	_, before := e.AccessList()
	// Make the final replacement fail in this fixture's disposable volume.
	// A storage fault also blocks AuthenticateToken. It is not a logout.
	p := filepath.Join(cfg.Data, "demo.json")
	if err := os.Rename(p, p+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	w := postScanPreview(t, h, key, "scan/selected", scanChoice(v, 1), 503)
	if _, after := e.AccessList(); !reflect.DeepEqual(before, after) || strings.Contains(w.Body.String(), cfg.Data) {
		t.Fatal("failed admission persisted an audit or exposed the storage path")
	}
}
