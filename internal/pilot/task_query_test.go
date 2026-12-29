package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func queryFixture(i int, at time.Time) *Task {
	return &Task{
		ID: fmt.Sprintf("%016x", i), Repo: "demo/checkout", Base: "main", Branch: "fp/test", Title: fmt.Sprintf("task %d", i),
		Created: at.Add(time.Duration(i%4) * time.Second), Updated: at.Add(time.Duration(i%7) * time.Second),
		Source: "manual", Status: "queued", Max: 3,
	}
}

func queryPage(t *testing.T, e *Engine, a AccessEntry, q TaskQuery) taskPage {
	t.Helper()
	v, err := e.QueryTasks(a, q, "")
	if err != nil {
		t.Fatal(err)
	}
	var page taskPage
	if err := json.Unmarshal(v.Body, &page); err != nil || page.Tasks == nil {
		t.Fatal("invalid task page", err)
	}
	return page
}

func TestTaskViewsContentAndScope(t *testing.T) {
	e := offline(t)
	a := AccessEntry{ID: "viewer", Scope: "selected", Repositories: []string{"demo/checkout"}}
	task := queryFixture(1, now())
	task.GoalID, task.DependsOn, task.Labels, task.Prioritized = "goal", []string{"prior"}, []string{"Urgent"}, true
	task.Key, task.Description, task.Summary, task.Diff, task.Error, task.Feedback = "secret-key", "private description", "private summary", "private diff", "private failure", "private feedback"
	task.Head, task.PR, task.Number, task.IssueNumber = "secret-head", "https://github.com/demo/checkout/pull/7", 7, 3
	task.Logs = []Event{{now(), "private log"}}
	task.JournalDigest, task.ApprovalID = "secret-journal", "secret-approval"
	task.Files = []string{"checkout/local.go"}
	task.PathInfo.Origin = []string{"checkout/hidden.go"}
	task.Repetition = repeatState{Signature: "secret-repeat", Count: 1}
	task.Calls = []CallRecord{{Time: now(), Stage: "code", Model: "private-model", Status: "ok", Cost: 1.25}}
	task.Cost = 1.25
	other := queryFixture(2, now())
	other.Repo = "demo/elsewhere"
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: other.Repo, Base: "main", Paths: []string{"src/"}})
	e.db.Tasks = []*Task{task, other}
	e.db.Spent = 5
	e.db.RepoSpend = map[string]float64{task.Repo: 1.25, other.Repo: 3.75}
	e.db.Scan = "private scan"
	e.db.RoleSpend = map[string]float64{"main": 5}
	original := digest(e.db)
	page := queryPage(t, e, a, TaskQuery{})
	if page.Total != 1 || len(page.Tasks) != 1 || page.Limit != 25 || page.Next != "" {
		t.Fatal(page)
	}
	full, err := e.StateView(a, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var complete struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(full.Body, &complete) != nil || len(complete.Tasks) != 1 {
		t.Fatal("bad full view")
	}
	detail, err := e.TaskDetail(a, task.ID, "")
	if err != nil || !bytes.Equal(complete.Tasks[0], detail.Body) ||
		!bytes.Contains(detail.Body, []byte("private description")) || !bytes.Contains(detail.Body, []byte("private-model")) {
		t.Fatal("detail must match the public single task", err)
	}
	if _, err = e.TaskDetail(a, other.ID, detail.ETag); !errors.Is(err, ErrNoTask) {
		t.Fatal("unauthorized detail")
	}
	summary, err := e.StateView(a, "summary", full.ETag)
	if err != nil {
		t.Fatal(err)
	}
	var s summaryView
	if json.Unmarshal(summary.Body, &s) != nil || !reflect.DeepEqual(s.Tasks, page.Tasks) ||
		s.View != "summary" || len(s.Actions[task.ID]) == 0 || len(s.TaskEstimates) != 1 || s.RoleSpend != nil {
		t.Fatal("missing dashboard fields")
	}
	got := s.Tasks[0]
	if !got.Prioritized || got.PR != task.PR || got.GoalID != "goal" || got.IssueNumber != 3 ||
		!slices.Equal(got.DependsOn, task.DependsOn) || !slices.Equal(got.Labels, task.Labels) {
		t.Fatal("missing summary metadata")
	}
	report, err := e.StateView(a, "report", summary.ETag)
	if err != nil {
		t.Fatal(err)
	}
	var r reportView
	if json.Unmarshal(report.Body, &r) != nil || r.View != "report" || len(r.Tasks) != 1 || len(r.Tasks[0].Calls) != 1 ||
		r.Tasks[0].Calls[0].Model != "private-model" || r.Spent != 1.25 || r.RepoLimits[task.Repo].Spent != 1.25 {
		t.Fatal("incorrect report ledger or calls")
	}
	all, err := e.StateView(AdminEntry(), "report", "")
	if err != nil || json.Unmarshal(all.Body, &r) != nil || r.Spent != 5 || len(r.Tasks) != 2 {
		t.Fatal("incorrect global report")
	}
	for _, v := range []TaskView{summary, report, full, detail} {
		for _, secret := range []string{other.Repo, other.ID, "private scan", "path_info", "checkout/hidden.go", "secret-repeat", "repeat_failure"} {
			if bytes.Contains(v.Body, []byte(secret)) {
				t.Fatal("private field", secret)
			}
		}
	}
	for _, v := range []TaskView{summary, report} {
		for _, key := range []string{"description", "summary", "diff", "approval_id", "journal_digest", "head", "branch", "key", "logs", "error", "feedback", "files", "path_info"} {
			if bytes.Contains(v.Body, []byte(`"`+key+`":`)) {
				t.Fatal("overshared", key)
			}
		}
	}
	if bytes.Contains(summary.Body, []byte(`"agent_calls"`)) || bytes.Contains(report.Body, []byte(`"title"`)) ||
		bytes.Contains(report.Body, []byte("Urgent")) || bytes.Contains(report.Body, []byte(task.PR)) || digest(e.db) != original {
		t.Fatal("projection escaped its boundary")
	}
	e.cfg.Repos[0].ExcludePaths = []string{"checkout/hidden.go"}
	e.invalidateView()
	for _, q := range []TaskQuery{{Q: task.Title}, {Label: "Urgent"}, {Q: "private description"}, {Q: "checkout/hidden.go"}} {
		if got := queryPage(t, e, a, q); got.Total != 0 || got.Next != "" {
			t.Fatal("filter inferred hidden text", q)
		}
	}
	redacted, err := e.TaskDetail(a, task.ID, detail.ETag)
	if err != nil || redacted.Body == nil || bytes.Contains(redacted.Body, []byte("private diff")) ||
		!bytes.Contains(redacted.Body, []byte(hiddenTaskTitle)) || digest(e.db) != original {
		t.Fatal("unredacted or destructive detail")
	}
	if got := queryPage(t, e, a, TaskQuery{}).Tasks[0]; got.Title != hiddenTaskTitle || got.Labels != nil {
		t.Fatal("unredacted list item")
	}
}

func TestTaskQueryKeysetPagination(t *testing.T) {
	e := offline(t)
	at := now()
	for i := range 137 {
		e.db.Tasks = append(e.db.Tasks, queryFixture((i*17)%137, at))
	}
	a := AdminEntry()
	original := slices.Clone(e.db.Tasks)
	for _, sortBy := range []string{"created_at", "updated_at"} {
		for _, size := range []int{1, 17, 100} {
			q := TaskQuery{Sort: sortBy, Limit: size}
			var ids []string
			for {
				p := queryPage(t, e, a, q)
				if p.Total != len(original) || p.Limit != size || len(p.Tasks) > size || len(ids) > len(original) {
					t.Fatal("bad pagination")
				}
				for _, row := range p.Tasks {
					ids = append(ids, row.ID)
				}
				if p.Next == "" {
					break
				}
				q.Cursor = p.Next
			}
			expected := slices.Clone(original)
			slices.SortFunc(expected, q.compare)
			if len(ids) != len(expected) || !slices.Equal(original, e.db.Tasks) {
				t.Fatal("missing rows or queue reordered")
			}
			for i, row := range expected {
				if ids[i] != row.ID {
					t.Fatalf("wrong %s row %d", sortBy, i)
				}
			}
		}
	}
	q := TaskQuery{Limit: 2}
	q.Cursor = queryPage(t, e, a, q).Next
	conflict := func(actor AccessEntry, q TaskQuery) {
		t.Helper()
		if _, err := e.QueryTasks(actor, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
			t.Fatal("stale cursor accepted", err)
		}
	}
	conflict(AccessEntry{ID: "reader", Scope: "all"}, q)
	edited := q
	edited.Status = "queued"
	conflict(a, edited)
	edited = q
	edited.Limit++
	conflict(a, edited)
	if err := e.SetTaskLabels(original[0].ID, []string{"edited"}); err != nil {
		t.Fatal(err)
	}
	conflict(a, q)
}

func TestTaskQueryFiltersAndDetailRevalidation(t *testing.T) {
	e := offline(t)
	target, other := queryFixture(1, now()), queryFixture(2, now())
	target.Title, target.Number, target.Paused, target.Labels = "Café Refund", 42, true, []string{"Auto QA"}
	other.Status, other.Archived = "failed", true
	e.db.Tasks = []*Task{target, other}
	a := AdminEntry()
	for _, q := range []TaskQuery{
		{Repo: target.Repo, Status: "queued", Source: "manual", Paused: "true", Archived: "false", Label: "auto qa", Q: "CAFÉ"},
		{Q: "QA"}, {Q: "#42"}, {Q: target.ID},
	} {
		if p := queryPage(t, e, a, q); p.Total != 1 || p.Tasks[0].ID != target.ID {
			t.Fatal("bad filter", q)
		}
	}
	if p := queryPage(t, e, a, TaskQuery{Archived: "true", Paused: "false"}); p.Total != 1 || p.Tasks[0].ID != other.ID {
		t.Fatal("archived filter")
	}
	before, err := e.TaskDetail(a, target.ID, "")
	at := target.Updated
	if err != nil || e.Pause(true) != nil {
		t.Fatal(err)
	}
	same, err := e.TaskDetail(a, target.ID, before.ETag)
	if err != nil || same.ETag != before.ETag || same.Body != nil || same.StateTag == before.StateTag {
		t.Fatal("unrelated update invalidated detail")
	}
	if err = e.SetTaskLabels(target.ID, []string{"new"}); err != nil {
		t.Fatal(err)
	}
	newer, err := e.TaskDetail(a, target.ID, same.ETag)
	if err != nil || newer.Body == nil || newer.ETag == same.ETag || target.Updated != at {
		t.Fatal("missed label update")
	}
}

func TestTaskViewsConcurrentSnapshots(t *testing.T) {
	e := offline(t)
	a := AdminEntry()
	task := queryFixture(1, now())
	e.db.Tasks = []*Task{task}
	e.db.RoleSpend = map[string]float64{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; i <= 80; i++ {
			e.mu.Lock()
			task.move("running", "updated")
			task.Cost = float64(i)
			e.db.Spent = task.Cost
			e.db.RoleSpend["main"] = task.Cost
			task.Labels = []string{fmt.Sprint(i)}
			task.Calls = append(task.Calls, CallRecord{Time: now(), Cost: 1})
			e.invalidateView()
			e.mu.Unlock()
		}
	}()
	defer func() { <-done }()
	for range 30 {
		snapshot, err := e.StateView(a, "summary", "")
		var s summaryView
		if err != nil || json.Unmarshal(snapshot.Body, &s) != nil || s.Tasks[0].Cost != s.RoleSpend["main"] {
			t.Fatal("inconsistent summary", err)
		}
		snapshot, err = e.StateView(a, "report", "")
		var r reportView
		if err != nil || json.Unmarshal(snapshot.Body, &r) != nil || r.Spent != float64(len(r.Tasks[0].Calls)) {
			t.Fatal("inconsistent report", err)
		}
		snapshot, err = e.TaskDetail(a, task.ID, "")
		var detail Task
		if err != nil || json.Unmarshal(snapshot.Body, &detail) != nil || detail.Cost != float64(len(detail.Calls)) {
			t.Fatal("inconsistent detail", err)
		}
	}
}

func BenchmarkTaskViews(b *testing.B) {
	cfg, _ := ReadConfig("")
	cfg.Data = b.TempDir()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	actor := AdminEntry()
	at := now()
	for i := range 1000 {
		task := queryFixture(i, at)
		task.Status, task.Archived = "merged", true
		task.Description = strings.Repeat("D", 1024)
		task.Diff = strings.Repeat("+ source line\n", 512)
		task.Logs = []Event{{at, strings.Repeat("event ", 80)}}
		task.Calls = make([]CallRecord, 8)
		e.db.Tasks = append(e.db.Tasks, task)
	}
	for _, view := range []string{"full", "summary", "summary-304", "report", "page-25", "detail"} {
		b.Run(view, func(b *testing.B) {
			prior := ""
			if view == "summary-304" {
				snap, _ := e.StateView(actor, "summary", "")
				prior = snap.ETag
			}
			b.ReportAllocs()
			var v TaskView
			for b.Loop() {
				switch view {
				case "page-25":
					v, err = e.QueryTasks(actor, TaskQuery{}, "")
				case "detail":
					v, err = e.TaskDetail(actor, e.db.Tasks[0].ID, "")
				default:
					v, err = e.StateView(actor, strings.TrimSuffix(view, "-304"), prior)
				}
				if err != nil || (v.Body == nil) != (view == "summary-304") {
					b.Fatal("bad benchmark response", err)
				}
			}
			b.ReportMetric(float64(len(v.Body)), "response-B")
		})
	}
}
