package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func pullFixture(i int, at time.Time, status string) *Task {
	t := queryFixture(i, at)
	t.Number, t.Head, t.Status = 2000+i, strings.Repeat("b", 40), status
	t.PR = fmt.Sprintf("https://github.com/%s/pull/%d", t.Repo, t.Number)
	return t
}

func readPullPage(t *testing.T, e *Engine, a AccessEntry, q PullQuery) pullPage {
	t.Helper()
	v, err := e.QueryPulls(a, q, "")
	var p pullPage
	if err != nil || json.Unmarshal(v.Body, &p) != nil || p.Pulls == nil || p.Mode != e.db.Mode || v.ETag == "" || v.StateTag == "" {
		t.Fatal("invalid page", err)
	}
	return p
}

func TestPullQueryVisibilityAndGroups(t *testing.T) {
	e := offline(t)
	_, actor, err := e.MintForRepos("阅读", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Mode, e.db.Mode = "live", "live"
	e.db.Bindings = pullBindings{}
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/another", Base: "main", Paths: []string{"src/"}})
	at := now()
	var tasks []*Task
	for i, status := range []string{"pr_open", "failed", "pr_open", "closed", "merged", "awaiting_approval", "cancelled", "reviewing", "queued", "failed", "pr_open", "pr_open", "closed"} {
		job := pullFixture(i, at, status)
		if i != 2 {
			e.db.Bindings[job.ID] = PullIdentity{RepoID: 1, PRID: int64(i + 1)}
		}
		tasks = append(tasks, job)
	}
	tasks[0].Title, tasks[0].Source, tasks[0].IssueNumber = "Fix a timeout", "issue", 314
	tasks[0].Description, tasks[0].Diff, tasks[0].Error = "private prompt", "private diff", "private failure"
	tasks[1].Title = "用户反馈 " + "provider-secret-0123456789"
	e.SetProviderKeys(map[string]string{"test": "provider-secret-0123456789"})
	tasks[1].PR = tasks[0].PR // mismatched number
	tasks[3].PR += "?unsafe=1"
	tasks[3].Archived, tasks[4].Archived = true, true
	tasks[9].Repo, tasks[9].Title = "demo/another", "cross repository"
	tasks[10].PathInfo.Published = []string{"../outside.txt"}
	g := Goal{ID: "private-project"}
	e.goalTasks = map[string]*Task{}
	for i, task := range tasks[11:] {
		task.ID, task.GoalID = g.taskID(i), g.ID
		e.goalTasks[task.ID] = task
	}
	tasks[11].Title = "sibling marker"
	tasks[12].Files = []string{"../hidden.txt"}
	e.db.Tasks = append(tasks, queryFixture(99, at))
	original := digest(e.db)
	want := map[string]int{"all": 9, "tracking": 1, "attention": 6, "closed": 1, "merged": 1}
	for group, count := range want {
		p := readPullPage(t, e, actor, PullQuery{Status: group})
		if !maps.Equal(want, p.Counts) || p.Total != count || len(p.Pulls) != count || p.Limit != 25 || p.Next != "" {
			t.Fatal(group, p)
		}
		for _, r := range p.Pulls {
			if group != "all" && r.Group != group {
				t.Fatal(group, r)
			}
			switch r.Number {
			case 2000:
				if r.Identity != "verified" || r.URL != tasks[0].PR || r.Issue != 314 {
					t.Fatal(r)
				}
			case 2001:
				if r.Title != privateText || r.URL != "" {
					t.Fatal("missed redaction")
				}
			case 2002:
				if r.Identity != "legacy" || r.Group != "attention" {
					t.Fatal(r)
				}
			case 2003:
				if r.URL != "" {
					t.Fatal("query string escaped")
				}
			}
		}
	}
	for _, q := range []string{"sibling marker", "cross repository", "provider-secret", "private", "unsafe", "#2010", "#2012"} {
		if p := readPullPage(t, e, actor, PullQuery{Q: q}); p.Total != 0 || p.Counts["all"] != 0 || p.Next != "" {
			t.Fatal("leaked search result", q, p)
		}
	}
	for _, q := range []string{"  tIMEOUT  ", "#314", "ISSUE", "#2000", tasks[0].ID} {
		if p := readPullPage(t, e, actor, PullQuery{Q: q, Repo: tasks[0].Repo}); p.Total != 1 || p.Pulls[0].ID != tasks[0].ID {
			t.Fatal(q, p)
		}
	}
	if p := readPullPage(t, e, actor, PullQuery{Archived: "true", Status: "closed"}); p.Total != 1 || p.Counts["all"] != 2 || p.Counts["merged"] != 1 {
		t.Fatal(p)
	}
	if p := readPullPage(t, e, AdminEntry(), PullQuery{Archived: "false"}); p.Total != 8 || digest(e.db) != original {
		t.Fatal("scope or state changed", p)
	}
}

func TestPullQueryCursorAndSession(t *testing.T) {
	e := offline(t)
	_, a, err := e.MintToken("read", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Scan(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	for e.step(t.Context()) {
	}
	q := PullQuery{Limit: 1}
	v, err := e.QueryPulls(a, q, "")
	if err != nil {
		t.Fatal(err)
	}
	p := readPullPage(t, e, a, q)
	if p.Total != 3 || p.Counts["tracking"] != 3 || p.Pulls[0].URL != "" || p.Next == "" {
		t.Fatal(p)
	}
	if cached, err := e.QueryPulls(a, q, v.ETag); err != nil || cached.Body != nil || cached.ETag != v.ETag {
		t.Fatal("304", err)
	}
	if root, err := e.QueryPulls(AdminEntry(), q, v.ETag); err != nil || root.Body == nil || root.ETag == v.ETag {
		t.Fatal("cross-role ETag")
	}
	tq := TaskQuery{Limit: 1, Sort: "updated_at"}
	other := queryPage(t, e, a, tq)
	tq.Cursor = p.Next
	if _, err := e.QueryTasks(a, tq, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("accepted pull cursor")
	}
	for _, q := range []PullQuery{{Limit: 1, Cursor: other.Next}, {Limit: 2, Cursor: p.Next}, {Limit: 1, Status: "tracking", Cursor: p.Next}} {
		if _, err := e.QueryPulls(a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
			t.Fatal(q, err)
		}
	}
	q.Cursor = p.Next
	if _, err := e.QueryPulls(AdminEntry(), q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("cross-role cursor")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if _, err = resumed.QueryPulls(a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("cursor survived restart", err)
	}
	q.Cursor = ""
	if page := readPullPage(t, resumed, a, q); page.Total != 3 || page.Pulls[0].ID != p.Pulls[0].ID {
		t.Fatal(page)
	}
	resumed.db.Access.Tokens[0].Expires = now().Add(-time.Second)
	if _, err := resumed.QueryPulls(a, q, v.ETag); !errors.Is(err, ErrAccountCredentials) {
		t.Fatal("accepted expired token", err)
	}
}

func TestPullQueryOrder(t *testing.T) {
	e := offline(t)
	e.cfg.Mode, e.db.Mode = "live", "live"
	at := now()
	for i := range 1000 {
		e.db.Tasks = append(e.db.Tasks, pullFixture((i*53)%1000, at, "merged"))
	}
	sorted := slices.Clone(e.db.Tasks)
	slices.SortFunc(sorted, TaskQuery{Sort: "updated_at"}.compare)
	i := 0
	for q := (PullQuery{Limit: 37}); ; {
		p := readPullPage(t, e, AdminEntry(), q)
		if p.Total != 1000 || len(p.Pulls) != min(37, 1000-i) {
			t.Fatal(i, p.Total)
		}
		for _, r := range p.Pulls {
			if r.ID != sorted[i].ID {
				t.Fatal("order", i, r.ID)
			}
			i++
		}
		if p.Next == "" {
			break
		}
		q.Cursor = p.Next
	}
	if i != 1000 {
		t.Fatal(i)
	}
}

func TestFailedPRDetailPermission(t *testing.T) {
	e, _, task, _ := failedPRJob(t)
	check := func(a AccessEntry, want bool) {
		t.Helper()
		detail, err := e.TaskDetail(a, task.ID, "")
		if err != nil || bytes.Contains(detail.Body, []byte(`"can_check_failed_pr":true`)) != want {
			t.Fatal(a.Role, want, err)
		}
	}
	check(AdminEntry(), true)
	for _, role := range []string{"operator", "viewer", "approver"} {
		_, a, err := e.MintForRepos(role, role, 1, []string{task.Repo})
		if err != nil {
			t.Fatal(err)
		}
		check(a, role == "operator")
	}
	task.Archived = true
	check(AdminEntry(), true)
	task.JournalDigest = "pending"
	check(AdminEntry(), false)
	task.JournalDigest = ""
	delete(e.db.Bindings, task.ID)
	check(AdminEntry(), false)
}

func BenchmarkPullQuery(b *testing.B) {
	cfg, _ := ReadConfig("")
	cfg.Data = b.TempDir()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	e.cfg.Mode, e.db.Mode = "live", "live"
	at := now()
	for i := range 1000 {
		e.db.Tasks = append(e.db.Tasks, pullFixture(i, at, "merged"))
	}
	for _, keyword := range []string{"", "task", "no matches"} {
		b.Run("q="+keyword, func(b *testing.B) {
			b.ReportAllocs()
			q := PullQuery{Q: keyword}
			for b.Loop() {
				v, err := e.QueryPulls(AdminEntry(), q, "")
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(v.Body)), "bytes/page")
			}
		})
	}
}
