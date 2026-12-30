package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"
)

func readIssuePage(t *testing.T, e *Engine, a AccessEntry, q IssueQuery) issuePage {
	t.Helper()
	v, err := e.QueryIssues(a, q, "")
	var p issuePage
	if err != nil || json.Unmarshal(v.Body, &p) != nil || p.Issues == nil || p.Mode != e.db.Mode || v.ETag == "" || v.StateTag == "" {
		t.Fatal("invalid issue page", err)
	}
	for _, marker := range []string{"private-body", "private-url", "key-fixture", "other-repo", "out-of-scope"} {
		if bytes.Contains(v.Body, []byte(marker)) {
			t.Fatal("exposed private data", marker)
		}
	}
	return p
}

func TestIssueQueryGroupsAndVisibility(t *testing.T) {
	e := offline(t)
	_, actor, err := e.MintForRepos("reader", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Mode, e.db.Mode = "live", "live"
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/other-repo", Base: "main"})
	e.SetProviderKeys(map[string]string{"test": "key-fixture-0123456789"})
	e.db.Bindings = pullBindings{}
	at := now()
	add := func(status string) *Task {
		n := len(e.db.Tasks)
		item := queryFixture(n, at)
		item.Status, item.Source, item.IssueNumber = status, "issue", 700+n
		item.Description, item.Diff, item.Summary = "private-body", "private-body", "private-body"
		item.Updated = at
		e.db.Tasks = append(e.db.Tasks, item)
		return item
	}
	for _, status := range []string{"queued", "running", "testing", "reviewing", "publishing", "awaiting_approval",
		"pr_open", "merged", "closed", "failed", "cancelled"} {
		add(status)
	}
	rows := e.db.Tasks
	rows[0].Paused, rows[0].Title = true, "Fix a Café"
	rows[4].JournalDigest, rows[5].JournalDigest = "private-body", "private-body"
	rows[6].Number, rows[6].PR, rows[6].Head = 42, "https://github.com/demo/checkout/pull/42", strings.Repeat("a", 40)
	e.db.Bindings[rows[6].ID] = PullIdentity{RepoID: 12, PRID: 33}
	rows[7].Archived = true
	rows[9].Title = "prefix-key-fixture-0123456789"
	rows[9].Number, rows[9].PR, rows[9].Head = 43, "https://private-url.invalid/pull/43", rows[6].Head
	rows[10].IssueNumber = rows[0].IssueNumber // same Issue, two different attempts at admission
	add("queued").Repo = "demo/other-repo"
	hidden := add("failed")
	hidden.Title, hidden.PathInfo.Published = "out-of-scope", []string{"../hidden.txt"}
	add("queued").IssueNumber = 0
	add("queued").IssueNumber = -1
	add("queued").Source = "manual"
	original := digest(e.db)
	want := map[string]int{"all": 10, "active": 5, "approval": 1, "linked": 2, "failed": 1, "cancelled": 1}
	for group, count := range want {
		p := readIssuePage(t, e, actor, IssueQuery{Status: group})
		if !maps.Equal(want, p.Counts) || p.Total != count || len(p.Issues) != count || p.Limit != 25 || p.Next != "" {
			t.Fatal(group, p)
		}
		for i, r := range p.Issues {
			if group != "all" && r.Group != group || r.Archived || r.Issue <= 0 || r.Source != "issue" || i > 0 && p.Issues[i-1].ID <= r.ID {
				t.Fatal("group, order or eligibility", r)
			}
			v, err := e.TaskDetail(actor, r.ID, "")
			var detail struct {
				Guard    string `json:"issue_guard"`
				Identity string `json:"pr_identity"`
			}
			if err != nil || json.Unmarshal(v.Body, &detail) != nil || detail.Guard != r.Guard || detail.Identity != r.Identity {
				t.Fatal("metadata diverged from detail", r, err)
			}
			switch r.Status {
			case "queued":
				if !r.Paused || r.Guard != "preflight" || r.Group != "active" {
					t.Fatal("paused Issue", r)
				}
			case "pr_open":
				if r.Identity != "verified" || r.URL != rows[6].PR || r.Number != 42 || r.Guard != "" {
					t.Fatal("verified PR", r)
				}
			case "failed":
				if r.Identity != "legacy" || r.Number != 43 || r.URL != "" || r.Title != privateText || r.Group != "failed" {
					t.Fatal("failed repair", r)
				}
			}
		}
	}
	for _, q := range []string{"issue", "other-repo", "out-of-scope", "key-fixture", "private-url", "private-body", "#711", "#712", "#713", "#714", "#715", "#0", "#-1"} {
		if p := readIssuePage(t, e, actor, IssueQuery{Q: q}); p.Total != 0 || p.Counts["all"] != 0 || p.Next != "" {
			t.Fatal("unexpected search hit", q, p)
		}
	}
	for q, n := range map[string]int{" CAFÉ ": 1, "checkout": 10, rows[0].ID: 1, "#700": 2, "#42": 1, "#43": 1} {
		if p := readIssuePage(t, e, actor, IssueQuery{Q: q, Repo: rows[0].Repo}); p.Total != n || p.Counts["all"] != n {
			t.Fatal(q, p)
		}
	}
	if p := readIssuePage(t, e, actor, IssueQuery{Archived: "true"}); p.Total != 1 || !p.Issues[0].Archived || p.Issues[0].Group != "linked" {
		t.Fatal(p)
	}
	if p := readIssuePage(t, e, actor, IssueQuery{Archived: "all"}); p.Total != 11 || p.Counts["linked"] != 3 {
		t.Fatal(p)
	}
	if p := readIssuePage(t, e, AdminEntry(), IssueQuery{Q: "#712"}); p.Total != 0 || digest(e.db) != original {
		t.Fatal("admin path scope or read-only contract", p)
	}
}

func TestIssueQueryDemoCursorAndSession(t *testing.T) {
	e := offline(t)
	_, a, err := e.MintToken("reader", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	at := now()
	for i := range 3 {
		task := queryFixture(i, at)
		task.Source, task.IssueNumber, task.Status = "issue", 51, "pr_open"
		e.db.Tasks = append(e.db.Tasks, task)
	}
	q := IssueQuery{Limit: 1}
	first := readIssuePage(t, e, a, q)
	if first.Next == "" || first.Total != 3 || first.Counts["linked"] != 3 || first.Issues[0].Guard != "" ||
		first.Issues[0].Identity != "" || first.Issues[0].URL != "" || first.Issues[0].Number != 0 {
		t.Fatal(first)
	}
	q.Archived = "false" // same as the implicit default
	pulls := readPullPage(t, e, a, q)
	q.Cursor = pulls.Next
	if _, err := e.QueryIssues(a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("issues accepted pull cursor", err)
	}
	q.Cursor = first.Next
	if _, err := e.QueryPulls(a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("pulls accepted issue cursor", err)
	}
	if _, err := e.QueryIssues(AdminEntry(), q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("cross-actor cursor", err)
	}
	for _, change := range []IssueQuery{{Limit: 1, Q: "#51"}, {Limit: 1, Status: "linked"}, {Limit: 1, Archived: "all"}, {Limit: 2}} {
		change.Cursor = q.Cursor
		if _, err := e.QueryIssues(a, change, ""); !errors.Is(err, ErrStaleTaskCursor) {
			t.Fatal("changed filter", change, err)
		}
	}
	for n := 1; n >= 0; n-- {
		p := readIssuePage(t, e, a, q)
		if p.Total != 3 || len(p.Issues) != 1 || p.Issues[0].ID != e.db.Tasks[n].ID || (p.Next == "") != (n == 0) {
			t.Fatal("order or cursor", p)
		}
		q.Cursor = p.Next
	}
	e.invalidateView()
	q.Cursor = first.Next
	if _, err := e.QueryIssues(a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("cursor survived state change", err)
	}
	q.Cursor = ""
	v, err := e.QueryIssues(a, q, "")
	if err != nil {
		t.Fatal(err)
	}
	e.db.Access.Tokens[0].Expires = now().Add(-time.Second)
	if _, err := e.QueryIssues(a, q, v.ETag); !errors.Is(err, ErrAccountCredentials) {
		t.Fatal("served conditional request after expiry", err)
	}
}
