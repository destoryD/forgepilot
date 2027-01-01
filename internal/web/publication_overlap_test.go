package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

type overlapDetail struct {
	pilot.Task
	Overlap *struct {
		Total    int    `json:"total"`
		Blocked  bool   `json:"blocked"`
		Revision string `json:"revision"`
		Hidden   bool   `json:"hidden"`
		Items    []struct {
			ID     string   `json:"task_id"`
			Kind   string   `json:"kind"`
			Number int      `json:"pr_number"`
			Shared int      `json:"shared"`
			Paths  []string `json:"paths"`
			Same   bool     `json:"same_patch"`
		} `json:"items"`
	} `json:"publication_overlap"`
}

func overlapID(n int) string { return fmt.Sprintf("%016x", n) }

// Open a paused production-format volume. The target and all neighbors edit
// the same six files. Different branches and review IDs remain independent.
func overlapServer(t *testing.T, neighbors ...string) (*pilot.Engine, http.Handler) {
	t.Helper()
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/v1"
	cfg.Approval, cfg.Files, cfg.InputPrice, cfg.OutputPrice = true, 8, 1, 1
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	s := pilot.State{Mode: "live", Paused: true, Schema: 9, Pending: map[string]forge.Publication{}, Bindings: map[string]pilot.PullIdentity{}}
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, kind := range append([]string{"approval"}, neighbors...) {
		id := overlapID(i + 1)
		task := &pilot.Task{ID: id, Key: id, Title: "task " + id, Repo: "demo/checkout", Base: "main", Branch: "forgepilot/" + id,
			Status: "awaiting_approval", Source: "manual", ApprovalID: strings.Repeat(id, 4), Attempt: 1, Max: 2, Created: stamp, Updated: stamp,
			Files: []string{"src/a", "src/b", "src/c", "src/d", "src/e", "src/f"}}
		s.Tasks = append(s.Tasks, task)
		if kind == "pull" {
			task.Status, task.ApprovalID, task.Head = "pr_open", "", strings.Repeat("b", 40)
			task.Number, task.PR = 53, "https://github.com/demo/checkout/pull/53"
			task.PathInfo.Published = slices.Clone(task.Files)
			s.Bindings[id] = pilot.PullIdentity{RepoID: 1, PRID: 51}
			continue
		}
		if kind == "hidden" {
			task.Files = append(task.Files, "src-private/hidden.go")
		}
		body := "change-" + id
		if kind == "same" {
			body = "change-" + overlapID(1)
		}
		pub := forge.Publication{Repo: task.Repo, Base: task.Base, Branch: task.Branch, Title: task.Title, Body: "internal-journal-marker",
			BaseSHA: strings.Repeat("a", 40), PreparedAt: stamp, Original: map[string]string{}, Changes: map[string]string{}}
		for _, path := range task.Files {
			pub.Original[path] = "old\n"
			pub.Changes[path] = body + "\n"
			task.Diff += fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -1,1 +1,1 @@\n-old\n+%s\n", path, path, body)
		}
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		task.JournalDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
		s.Pending[id] = pub
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := pilot.Open(cfg, webhookClients{}, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("HTTP decision tried to execute repository code")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, Handler(e, fixtureRoot)
}

func overlapRead(t *testing.T, h http.Handler, key string, n int, prior string, status int) (overlapDetail, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+overlapID(n), nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("If-None-Match", prior)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	tag := w.Header().Get("ETag")
	if w.Code != status || tag == "" || (tag == prior) != (status == 304) || w.Header().Get("X-State-Tag") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected conditional response %d want %d", w.Code, status)
	}
	var d overlapDetail
	if status == 304 {
		if w.Body.Len() != 0 {
			t.Fatal("cached response had body")
		}
	} else {
		if json.Unmarshal(w.Body.Bytes(), &d) != nil || d.ID != overlapID(n) {
			t.Fatal("invalid detail")
		}
		for _, private := range []string{"internal-journal-marker", "src-private", "publication_proofs", "pr_bindings"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatal("private field in detail", private)
			}
		}
		if d.Overlap != nil && d.Overlap.Revision == "" && strings.Contains(w.Body.String(), `"revision":`) {
			t.Fatal("an unavailable confirmation must omit revision")
		}
		if d.Overlap != nil && d.Overlap.Hidden && strings.Contains(w.Body.String(), overlapID(2)) {
			t.Fatal("hidden neighbor ID exposed")
		}
	}
	return d, tag
}

func overlapDecision(task overlapDetail, decision, rev string, confirm bool) string {
	return fmt.Sprintf(`{"id":%q,"decision":%q,"approval_id":%q,"feedback":"reviewed","overlap_confirmed":%t,"overlap_revision":%q}`, task.ID, decision, task.ApprovalID, confirm, rev)
}

func TestApprovalFeedbackHTTP(t *testing.T) {
	e, h := overlapServer(t, "approval")
	key, _, err := e.MintToken("reviewer", "approver", 1)
	if err != nil {
		t.Fatal(err)
	}
	task, tag := overlapRead(t, h, key, 1, "", 200)
	reject := func(note string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]string{
			"id": task.ID, "approval_id": task.ApprovalID, "decision": "reject", "feedback": note,
		})
		if err != nil {
			t.Fatal(err)
		}
		accountHTTP(t, h, key, "v1/decide", string(body), want)
	}
	note := strings.Repeat("🟢", 996) + "\n\t验收"
	for _, invalid := range []string{" \t\n", note + "甲", "保留\u0000尾注", "移除\u0087标记"} {
		reject(invalid, 409)
		overlapRead(t, h, key, 1, tag, 304)
	}
	reject("\u0085"+note+"\u3000", 200)
	reject(note, 409)
	final, _ := overlapRead(t, h, key, 1, tag, 200)
	if final.Status != "failed" || final.ApprovalID != "" {
		t.Fatal("rejected approval still active")
	}
}

func TestPublicationOverlapHTTP(t *testing.T) {
	e, h := overlapServer(t, "approval")
	grant := func(role, repo string) string {
		t.Helper()
		key, _, err := e.MintForRepos(role, role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	app := grant("approver", "demo/checkout")
	actor, ok := e.AuthenticateToken(app)
	if !ok {
		t.Fatal("invalid test authority")
	}
	d, tag := overlapRead(t, h, app, 1, "", 200)
	o := d.Overlap
	if o == nil || o.Blocked || o.Hidden || o.Total != 1 || len(o.Items) != 1 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(o.Revision) {
		t.Fatal("missing approver challenge", o)
	}
	item := o.Items[0]
	if item.ID != overlapID(2) || item.Kind != "approval" || item.Shared != 6 || item.Same || item.Number != 0 || !slices.Equal(item.Paths, []string{"src/a", "src/b", "src/c", "src/d", "src/e"}) {
		t.Fatal("unexpected overlap", item)
	}
	confirm := overlapDecision(d, "approve", o.Revision, true)
	// Unscoped readers and root share dashboard validators. A private
	// approval revision must still change the tag for this task detail.
	admin, adminTag := overlapRead(t, h, fixtureRoot, 1, "", 200)
	if admin.Overlap == nil || admin.Overlap.Revision == "" || admin.Overlap.Revision == o.Revision {
		t.Fatal("shared confirmation across actors")
	}
	reader, _, err := e.MintToken("global viewer", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	visible, _ := overlapRead(t, h, reader, 1, adminTag, 200)
	if visible.Overlap == nil || visible.Overlap.Revision != "" {
		t.Fatal("administrator approval revision exposed")
	}
	accountHTTP(t, h, fixtureRoot, "decide", confirm, 409)
	for _, role := range []string{"operator", "viewer"} {
		key := grant(role, "demo/checkout")
		read, _ := overlapRead(t, h, key, 1, tag, 200)
		if read.Overlap == nil || read.Overlap.Revision != "" || len(read.Overlap.Items) != 1 || !slices.Equal(read.Overlap.Items[0].Paths, item.Paths) {
			t.Fatal("bad observer projection", role)
		}
		accountHTTP(t, h, key, "decide", confirm, 403)
	}
	other := grant("approver", "demo/other")
	accountHTTP(t, h, other, "tasks/"+d.ID, "", 404)
	accountHTTP(t, h, other, "v1/decide", confirm, 403)
	for _, path := range []string{"state", "state?view=summary", "state?view=report", "tasks"} {
		raw := accountHTTP(t, h, fixtureRoot, path, "", 200)
		if strings.Contains(raw, "publication_overlap") || strings.Contains(raw, o.Revision) || strings.Contains(raw, "internal-journal-marker") {
			t.Fatal("detail-only data exposed", path)
		}
	}
	neighbor, otherTag := overlapRead(t, h, app, 2, "", 200)
	if neighbor.Overlap == nil || neighbor.Overlap.Revision == "" || neighbor.Overlap.Revision == o.Revision {
		t.Fatal("challenge not target-specific")
	}
	accountHTTP(t, h, app, "decide", fmt.Sprintf(`{"id":%q,"decision":"approve","approval_id":%q}`, d.ID, d.ApprovalID), 409)
	for _, body := range []string{
		overlapDecision(d, "approve", o.Revision, false), overlapDecision(d, "approve", "", true),
		overlapDecision(d, "approve", neighbor.Overlap.Revision, true),
		overlapDecision(d, "reject", o.Revision, true), overlapDecision(d, "reject", o.Revision, false), overlapDecision(d, "reject", "", true),
	} {
		accountHTTP(t, h, app, "v1/decide", body, 409)
	}
	accountHTTP(t, h, app, "decide", strings.Replace(confirm, "true", `"yes"`, 1), 400)
	accountHTTP(t, h, app, "decide", strings.Replace(confirm, "true", `false,"overlap_confirmed":true`, 1), 400)
	overlapRead(t, h, app, 1, tag, 304)
	accountHTTP(t, h, app, "v1/decide", confirm, 200)
	accountHTTP(t, h, app, "decide", confirm, 409)
	pending, _ := overlapRead(t, h, app, 1, tag, 200)
	if pending.Status != "queued" || pending.Overlap != nil || pending.ApprovalID != "" {
		t.Fatal("unexpected decision state")
	}
	// The other task has not changed, but its warning and HTTP validator must.
	left, _ := overlapRead(t, h, app, 2, otherTag, 200)
	if left.Overlap == nil || !left.Overlap.Blocked || left.Overlap.Revision != "" || len(left.Overlap.Items) != 1 || left.Overlap.Items[0].Kind != "publishing" || left.ApprovalID != neighbor.ApprovalID {
		t.Fatal("missing publication block", left.Overlap)
	}
	accountHTTP(t, h, app, "decide", overlapDecision(neighbor, "approve", neighbor.Overlap.Revision, true), 409)
	accountHTTP(t, h, app, "decide", overlapDecision(left, "reject", "", false), 200)
	_, events := e.AccessList()
	count := 0
	idJSON, _ := json.Marshal(d.ID)
	want := fmt.Sprintf("%x", sha256.Sum256(idJSON))[:24]
	for _, event := range events {
		if event.Action != "publication.overlap" {
			continue
		}
		count++
		if event.Target != want || event.Actor != actor.ID || event.Role != "approver" {
			t.Fatal("incorrect overlap audit attribution")
		}
	}
	if count != 1 {
		t.Fatal("expected one accepted overlap approval", count)
	}
}

func TestPublicationOverlapHTTPStale(t *testing.T) {
	_, h := overlapServer(t, "approval", "approval")
	old, tag := overlapRead(t, h, fixtureRoot, 1, "", 200)
	if old.Overlap == nil || old.Overlap.Total != 2 || old.Overlap.Revision == "" {
		t.Fatal("missing initial revision")
	}
	for _, n := range []int{3, 2} {
		row, _ := overlapRead(t, h, fixtureRoot, n, "", 200)
		accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(row, "reject", "", false), 200)
		now, nextTag := overlapRead(t, h, fixtureRoot, 1, tag, 200)
		if now.ApprovalID != old.ApprovalID {
			t.Fatal("neighbor changed target approval")
		}
		accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(old, "approve", old.Overlap.Revision, true), 409)
		if n == 3 {
			if now.Overlap == nil || now.Overlap.Total != 1 || now.Overlap.Revision == "" || now.Overlap.Revision == old.Overlap.Revision {
				t.Fatal("stale neighbor revision")
			}
		} else if now.Overlap != nil {
			t.Fatal("stale overlap after rejection")
		}
		old, tag = now, nextTag
	}
	accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(old, "approve", "", true), 409)
	accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(old, "approve", strings.Repeat("f", 64), false), 409)
	accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(old, "approve", "", false), 200)
}

func TestPublicationOverlapHTTPVisibility(t *testing.T) {
	for _, kind := range []string{"pull", "same", "hidden", "mixed", "many"} {
		t.Run(kind, func(t *testing.T) {
			rows := []string{kind}
			if kind == "many" {
				rows = slices.Repeat([]string{"approval"}, 9)
			} else if kind == "mixed" {
				rows = []string{"hidden", "approval"}
			}
			_, h := overlapServer(t, rows...)
			d, _ := overlapRead(t, h, fixtureRoot, 1, "", 200)
			o := d.Overlap
			if o == nil || o.Items == nil || o.Hidden != (kind == "hidden" || kind == "mixed") {
				t.Fatal("missing visible projection", o)
			}
			if kind == "pull" {
				if o.Blocked || o.Revision == "" || len(o.Items) != 1 || o.Items[0].Kind != "pull" || o.Items[0].Number != 53 {
					t.Fatal("missing pull warning", o)
				}
				accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(d, "approve", o.Revision, true), 200)
				return
			}
			if !o.Blocked || o.Revision != "" {
				t.Fatal("unsafe approval", kind)
			}
			switch kind {
			case "same":
				if len(o.Items) != 1 || !o.Items[0].Same {
					t.Fatal("same patch not identified")
				}
			case "many":
				if len(o.Items) != 8 || o.Total != 9 {
					t.Fatal("missing item limit", o)
				}
			case "hidden":
				if o.Total != 0 || len(o.Items) != 0 {
					t.Fatal("invisible overlap disclosed", o)
				}
			case "mixed":
				if o.Total != 1 || len(o.Items) != 1 || o.Items[0].ID != overlapID(3) {
					t.Fatal("visible and hidden records counted together")
				}
			}
			accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(d, "approve", strings.Repeat("f", 64), true), 409)
			accountHTTP(t, h, fixtureRoot, "decide", overlapDecision(d, "reject", "", false), 200)
		})
	}
}
