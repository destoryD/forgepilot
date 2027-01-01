package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func queueGoal(t *testing.T, e *pilot.Engine, repo, title string) pilot.GoalProgress {
	t.Helper()
	id, created, err := e.CreateGoal(pilot.GoalRequest{Repo: repo, Title: title,
		Steps: []pilot.GoalStep{{Title: "Build"}, {Title: "Verify", DependsOn: []int{1}}}})
	if err != nil || !created {
		t.Fatal("create goal", err)
	}
	g := e.GoalBoard().Goals[0]
	if g.ID != id || len(g.Steps) != 2 {
		t.Fatal("missing goal")
	}
	return g
}

func queueBody(t *testing.T, g pilot.GoalProgress, action string, ids ...string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"goal_id": g.ID, "revision": g.QueueRevision, "action": action, "ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func postGoalQueue(t *testing.T, h http.Handler, token, path string, body io.Reader, want int) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/"+path, body)
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("X-API-Version") != "1" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s returned %d, want %d", path, w.Code, want)
	}
	if want == 200 {
		var out struct {
			Updated int
			Message string
		}
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Updated != 2 || out.Message == "" {
			t.Fatal("missing successful queue count or message")
		}
		return ""
	}
	var result map[string]string
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 3 || result["code"] != errorCode(want) ||
		result["error"] == "" || result["request_id"] == "" || result["request_id"] != w.Header().Get("X-Request-ID") {
		t.Fatal("unexpected queue error envelope")
	}
	return result["error"]
}

// Authentication runs before the body is read. Revoke at that boundary to
// exercise the engine's second credential check without a timing race.
type revokeOnQueueRead struct {
	io.Reader
	revoke func()
}

func (b *revokeOnQueueRead) Read(p []byte) (int, error) {
	if b.revoke != nil {
		b.revoke()
		b.revoke = nil
	}
	return b.Reader.Read(p)
}

func TestGoalQueueHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	op, actor, err := e.MintForRepos("ops", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	global, operator, err := e.MintToken("global", "operator", 1)
	if err != nil {
		t.Fatal(err)
	}
	var readers []string
	for _, role := range []string{"viewer", "approver"} {
		key, _, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		readers = append(readers, key)
	}
	private := queueGoal(t, e, "demo/private", "Private")
	other := queueGoal(t, e, "demo/checkout", "Another plan")
	target := queueGoal(t, e, "demo/checkout", "Selected plan")
	get := goalReader(t, h)
	const path, versioned = "goals/queue", "v1/goals/queue"
	board := "v1/goals?view=summary&focus=" + target.ID
	read := func(token string) pilot.GoalProgress {
		t.Helper()
		w := get(token, board, "", 200)
		var b pilot.GoalBoard
		if json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Goals) == 0 || b.Goals[0].ID != target.ID ||
			b.Goals[0].QueueRevision == "" || len(b.Goals[0].Steps) != 2 {
			t.Fatal("missing queue controls")
		}
		return b.Goals[0]
	}
	before := read(op)
	tag := get(op, board, "", 200).Header().Get("ETag")
	first, last := before.Steps[0].ID, before.Steps[1].ID
	pause := queueBody(t, before, "pause", first, last)
	post := func(token, route, raw string, want int) string {
		t.Helper()
		return postGoalQueue(t, h, token, route, strings.NewReader(raw), want)
	}
	_, initial := e.AccessList()
	post("", path, pause, 401)
	for _, key := range readers {
		view := get(key, board, "", 200).Body.String()
		if strings.Contains(view, `"queue_revision"`) || strings.Contains(view, `"queue_actions"`) {
			t.Fatal("read-only role received controls")
		}
		post(key, versioned, pause, 403)
	}
	for _, raw := range []string{"null", "{}", `{"extra":1,` + pause[1:], `{"Action":"pause",` + pause[1:],
		queueBody(t, before, "cancel", first), queueBody(t, before, "pause"), queueBody(t, before, "pause", first, first)} {
		post(op, path, raw, 400)
	}
	for _, raw := range []string{
		queueBody(t, private, "pause", private.Steps[0].ID),
		queueBody(t, before, "pause", first, private.Steps[0].ID),
		queueBody(t, before, "pause", first, other.Steps[0].ID),
		queueBody(t, before, "pause", first, "0000000000000000"),
		strings.Replace(pause, before.ID, "0000000000000000", 1),
	} {
		if post(op, versioned, raw, 403) != pilot.ErrGoalQueueForbidden.Error() {
			t.Fatal("revealed whether the goal or step exists")
		}
	}
	if _, events := e.AccessList(); len(events) != len(initial) || read(op).QueueRevision != before.QueueRevision {
		t.Fatal("rejected selection changed queue or audit")
	}
	get(op, board, tag, 304)
	post(op, versioned, pause, 200)
	get(op, board, tag, 200)
	if post(op, path, pause, 409) != pilot.ErrGoalQueueStale.Error() {
		t.Fatal("accepted or misclassified a stale selection")
	}
	paused := read("admin")
	for _, step := range paused.Steps {
		if !step.Paused || !slices.Contains(step.QueueActions, "resume") || slices.Contains(step.QueueActions, "pause") {
			t.Fatal("stale paused step controls")
		}
	}
	post("admin", path, queueBody(t, paused, "pause", first, last), 409)
	post("admin", path, queueBody(t, paused, "resume", first, last), 200)
	post(global, versioned, queueBody(t, read(global), "prioritize", first, last), 200)
	priority := read(op)
	for _, step := range priority.Steps {
		if step.Paused || !step.StatusPriority || slices.Contains(step.QueueActions, "prioritize") {
			t.Fatal("priority step offered repeated prioritization")
		}
	}
	post(op, path, queueBody(t, priority, "prioritize", first), 409)
	_, events := e.AccessList()
	if len(events) != len(initial)+3 {
		t.Fatal("unexpected extra queue audit")
	}
	for i, want := range []struct{ action, actor string }{
		{"goals.prioritize", operator.ID}, {"goals.resume", "root"}, {"goals.pause", actor.ID},
	} {
		if events[i].Action != want.action || events[i].Target != target.ID || events[i].Actor != want.actor {
			t.Fatal("incorrect queue audit", want.action)
		}
	}
	current := queueBody(t, priority, "pause", first, last)
	revoke := &revokeOnQueueRead{strings.NewReader(current), func() {
		if err := e.RevokeToken(actor.ID); err != nil {
			t.Fatal(err)
		}
	}}
	postGoalQueue(t, h, op, path, revoke, 401)
	post(op, versioned, current, 401)
	if _, after := e.AccessList(); len(after) != len(events)+1 || after[0].Action != "token.revoke" || read("admin").Steps[0].Paused {
		t.Fatal("revoked write reached queue or audit")
	}
}

func TestGoalQueueRestoreReviewHTTP(t *testing.T) {
	snapshot := `{"mode":"live","schema_version":10,"paused":true,"restore_review":{"id":"12345678901234567890123456789012","source_sha256":"` + strings.Repeat("ab", 32) + `","restored_at":"2026-06-21T13:00:07Z","webhooks":0,"interrupted_calls":0,"spent_usd":0}}`
	e, _ := webhookServerSnapshot(t, []byte(snapshot))
	h := Handler(e, "admin")
	g := queueGoal(t, e, "demo/checkout", "Review restored queue")
	first, last := g.Steps[0].ID, g.Steps[1].ID
	postGoalQueue(t, h, "admin", "goals/queue", strings.NewReader(queueBody(t, g, "pause", first, last)), 200)
	paused := e.GoalBoard().Goals[0]
	if paused.QueueRevision != "" || len(paused.Steps[0].QueueActions)+len(paused.Steps[1].QueueActions) != 0 {
		t.Fatal("resume offered during restore review")
	}
	postGoalQueue(t, h, "admin", "v1/goals/queue", strings.NewReader(queueBody(t, g, "resume", first, last)), 409)
	if _, events := e.AccessList(); len(events) != 1 || events[0].Action != "goals.pause" {
		t.Fatal("blocked resume changed audit")
	}
}

func TestGoalQueueStorageFailureHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	g := queueGoal(t, e, "demo/checkout", "Persist all steps")
	body := queueBody(t, g, "pause", g.Steps[0].ID, g.Steps[1].ID)
	// Make replacement of this disposable volume's state file fail.
	p := filepath.Join(cfg.Data, "demo.json")
	if err := os.Rename(p, p+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	msg := postGoalQueue(t, Handler(e, "admin"), "admin", "goals/queue", strings.NewReader(body), 503)
	if _, events := e.AccessList(); len(events) != 0 || msg != pilot.ErrGoalQueueUnavailable.Error() {
		t.Fatal("failed update wrote an audit or exposed storage details")
	}
	for _, step := range e.GoalBoard().Goals[0].Steps {
		if step.Paused {
			t.Fatal("failed update left a partially paused goal")
		}
	}
}
