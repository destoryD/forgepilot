package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func lessonPair(t *testing.T, category string) (*Engine, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	check := e.test
	if category == "测试失败" {
		e.test = func(context.Context, string, []string, map[string]string) (string, error) {
			return "private-test-output", agent.ErrTestFailed
		}
	} else {
		f.reject = true
	}
	if !e.step(t.Context()) || job.Status != "queued" || e.db.History[job.ID][0].Failure != category {
		t.Fatal("no first failure", job.Status, job.Error)
	}
	job.Next = time.Time{}
	f.reject, e.test = false, check
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(f.publications) != 0 {
		t.Fatal("missing independent review", job.Status, job.Error)
	}
	return e, job
}

func TestKnowledgeLessonsLive(t *testing.T) {
	for _, category := range []string{"测试失败", "审查未通过"} {
		t.Run(category, func(t *testing.T) {
			e, job := lessonPair(t, category)
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			before := digest(x.db)
			k, err := x.SearchKnowledge(job.Repo, category+" src/y", "lessons", 1)
			if err != nil || k.HistoryMatches != 1 || len(k.History) != 1 || k.FileMatches != 0 || digest(x.db) != before {
				t.Fatal("missing pair or read changed state", k, err)
			}
			row := k.History[0]
			want := KnowledgeLesson{category, 1, 2, x.db.History[job.ID][1].Finished.UTC()}
			if row.ID != job.ID || row.Status != "awaiting_approval" || row.PR != 0 || row.URL != "" ||
				row.Lesson == nil || *row.Lesson != want || !slices.Equal(row.Files, []string{"src/y"}) {
				t.Fatal("wrong pair", row)
			}
			raw, _ := json.Marshal(k)
			for _, field := range []string{"private-test-output", "check y", "fixed", "expected behavior", "diff", "feedback", "review_rejected", "prompt_tokens"} {
				if bytes.Contains(raw, []byte(field)) {
					t.Fatal("exposed private content", field)
				}
			}
			row.Lesson.Category, row.Files[0] = "changed", "modified"
			for _, kind := range []string{"", "all", "tasks", "files", "failures", "prs"} {
				normal, err := x.SearchKnowledge(job.Repo, "", kind, 1)
				raw, _ := json.Marshal(normal)
				if err != nil || bytes.Contains(raw, []byte(`"lesson"`)) {
					t.Fatal("changed ordinary response", kind, err)
				}
			}
			if x.Decide(job.ID, job.ApprovalID, "approve", "") != nil || !x.step(t.Context()) || len(f.publications) != 1 || len(f.requested) != 0 {
				t.Fatal("approval replay regenerated a patch")
			}
			k, err = x.SearchKnowledge(job.Repo, "#9 "+category, "lessons", 1)
			if err != nil || len(k.History) != 1 || k.History[0].Status != "pr_open" || k.History[0].URL != "https://github.com/demo/checkout/pull/9" ||
				k.History[0].Lesson == nil || *k.History[0].Lesson != want || !slices.Equal(k.History[0].Files, []string{"src/y"}) {
				t.Fatal("replay replaced the evidence", k, err)
			}
		})
	}
}

type lessonWriter struct {
	*recorder
	summary string
	refusal string
}

func (f *lessonWriter) Propose(ctx context.Context, in agent.Task) (agent.Proposal, error) {
	out, err := f.recorder.Propose(ctx, in)
	if f.summary != "" {
		out.Summary = f.summary
	}
	return out, err
}

func (f *lessonWriter) Review(ctx context.Context, in agent.Task, p agent.Proposal) (agent.Review, error) {
	out, err := f.recorder.Review(ctx, in, p)
	if f.refusal != "" {
		out.Approved = false
		out.Feedback = f.refusal
	}
	return out, err
}

func TestKnowledgeLessonsTypedFailure(t *testing.T) {
	for _, tc := range []struct {
		name, summary, refusal string
		want                   int
	}{
		{"review mentions tests", "", "请补充测试，覆盖 Docker 和 timeout", 1},
		{"suppressed summary", "password: example-only", "需修改", 0},
		{"oversize patch history", "", "需修改", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"require_approval":true}`)
			job := e.db.Tasks[0]
			e.models = &lessonWriter{f, tc.summary, tc.refusal}
			if !e.step(t.Context()) || job.Status != "queued" || len(job.Calls) != 2 || !bool(job.Calls[1].ReviewRejected) {
				t.Fatal("expected a completed refusal", job.Status, job.Error)
			}
			e.models = f
			job.Next = time.Time{}
			if !e.step(t.Context()) || job.Status != "awaiting_approval" {
				t.Fatal("missing reviewed patch", job.Status)
			}
			old := &e.db.History[job.ID][0]
			if tc.name == "oversize patch history" {
				old.Truncated = true
			}
			if tc.summary != "" && old.Summary != "" {
				t.Fatal("unexpected retained summary")
			}
			k, err := e.SearchKnowledge(job.Repo, "", "lessons", 1)
			if err != nil || k.HistoryMatches != tc.want || len(k.History) != tc.want ||
				tc.want == 1 && (old.Failure != "审查未通过" || k.History[0].Lesson.Category != "审查未通过") {
				t.Fatalf("wrong lesson count %d, failure %q, err %v", k.HistoryMatches, old.Failure, err)
			}
		})
	}
}

func TestKnowledgeLessonsManualTitleTail(t *testing.T) {
	e, task := lessonPair(t, "测试失败")
	task.Source = "manual"
	task.Title = strings.Repeat("🚀", 155) + "末尾验收点"
	for _, kind := range []string{"tasks", "all", "lessons"} {
		got, err := e.SearchKnowledge(task.Repo, "末尾验收点", kind, 1)
		if err != nil || got.HistoryMatches != 1 || len(got.History) != 1 || got.History[0].Title != task.Title {
			t.Fatalf("%s: missing manual title tail: %d, %v", kind, got.HistoryMatches, err)
		}
	}
}

func TestKnowledgeLessonsRequireVisibleEvidence(t *testing.T) {
	e, job := lessonPair(t, "审查未通过")
	original := callSnapshot(t, e)
	repo := e.cfg.Repos[0]
	const key = "fixture-model-credential-153"
	e.models = &agent.Client{APIKey: key}
	for _, mode := range []string{
		"hidden", "old path", "scope", "review path", "sensitive title", "private diff", "current diff", "log", "private summary", "private review", "private model",
		"demo", "simulated", "replay", "unknown", "rate limit", "no patch", "empty files", "no verdict", "legacy refusal",
		"missing calls", "wrong time", "wrong charge", "no reviewer", "rejected again", "published failure", "later failure", "wrong category",
	} {
		t.Run(mode, func(t *testing.T) {
			e.db = readCallState(t, original)
			e.cfg.Repos[0] = repo
			task := e.find(job.ID)
			rows := e.db.History[job.ID]
			switch mode {
			case "hidden":
				rows[0].Hidden = true
			case "old path":
				rows[0].Files = []string{"other/removed.go"}
			case "scope":
				e.cfg.Repos[0].ExcludePaths = []string{"src/elsewhere/"}
			case "review path":
				e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
				task.PathInfo.Scope = indexScope(e.cfg.Repos[0])
				rows[1].Review = "see src/private/file.go"
			case "sensitive title":
				task.Title = "password: example-only"
			case "private diff":
				rows[0].Diff += key
			case "current diff":
				task.Diff = "password: example-only"
			case "log":
				task.Logs[0].Message = "token: example-only"
			case "private summary":
				rows[1].Summary = key
			case "private review":
				rows[1].Review = "token: example-only"
			case "private model":
				task.Calls[1].Model = key
			case "demo":
				e.db.Mode = "demo"
			case "simulated":
				rows[1].Simulated = true
			case "replay":
				rows[1].Replay = true
			case "unknown":
				rows[0].Failure = "执行失败"
			case "rate limit":
				rows[0].Failure, rows[0].Calls, rows[0].Cost = "重审前 GitHub 限流", 0, 0
				task.Calls = task.Calls[2:]
			case "no patch":
				rows[1].Diff = ""
			case "empty files":
				rows[0].Files = nil
			case "no verdict":
				rows[1].Review = ""
			case "legacy refusal":
				task.Calls[1].ReviewRejected = false
				task.Calls[1].Status = "failed"
			case "missing calls":
				task.Calls = task.Calls[1:]
			case "wrong time":
				task.Calls[1].Time = rows[0].Started.Add(-time.Minute)
			case "wrong charge":
				rows[0].Cost++
			case "no reviewer":
				task.Calls[3].Stage = "code"
			case "rejected again":
				task.Calls[3].ReviewRejected = true
			case "published failure":
				rows[0].PR = 27
			case "later failure":
				rows[0], rows[1] = rows[1], rows[0]
				task.Calls = append(slices.Clone(task.Calls[2:]), task.Calls[:2]...)
			case "wrong category":
				rows[0].Failure = "测试失败"
			}
			for _, query := range []string{"", "审查未通过", "src/y"} {
				page, err := e.SearchKnowledge(job.Repo, query, "lessons", 1)
				if err != nil || page.HistoryMatches != 0 || len(page.History) != 0 {
					t.Fatal("ineligible task counted", page, err)
				}
			}
		})
	}
}

func TestKnowledgeLessonsStoredOrderAndPages(t *testing.T) {
	e, job := lessonPair(t, "审查未通过")
	history := e.db.History[job.ID]
	// A newer pair has an earlier clock reading and reused numbers.
	// Only the storage order and matching call boundaries are authoritative.
	when := history[0].Started.Add(-time.Hour)
	failed, reviewed := history[0], history[1]
	failed.Started, failed.Finished, failed.Failure = when, when, "测试失败"
	failed.Calls, failed.Cost = 1, job.Calls[0].Cost
	reviewed.Started, reviewed.Finished, reviewed.Attempt = when, when, failed.Attempt
	for _, c := range []CallRecord{job.Calls[0], job.Calls[2], job.Calls[3]} {
		c.Time, c.Attempt = when, failed.Attempt
		job.Calls = append(job.Calls, c)
	}
	history = append(history, failed, reviewed)
	e.db.Tasks = nil
	for i := range 15 {
		row := *job
		row.ID, row.Title = fmt.Sprintf("%016x", i+1), fmt.Sprintf("Order %d", i)
		row.Status, row.Archived = "merged", true
		row.Number, row.PR = i+1, "https://invalid.example/hidden"
		rows := slices.Clone(history)
		if i == 12 || i == 14 {
			// Even an older hidden attempt must not be counted via a
			// newer pair on an unrendered page.
			rows[0].Hidden = true
		}
		e.db.History[row.ID] = rows
		e.db.Tasks = append(e.db.Tasks, &row)
	}
	for _, term := range []string{"", "Order 测试失败"} {
		for page, count := range map[int]int{1: 12, 2: 1} {
			k, err := e.SearchKnowledge(job.Repo, term, "lessons", page)
			if err != nil || k.Pages != 2 || k.HistoryMatches != 13 || len(k.History) != count {
				t.Fatal("wrong visible count", term, page, k, err)
			}
			for _, row := range k.History {
				want := KnowledgeLesson{"测试失败", 1, 1, when.UTC()}
				if row.Lesson == nil || *row.Lesson != want || row.Status != "merged" || !row.Archived || strings.Contains(row.URL, "invalid.example") {
					t.Fatal("wrong pair or task fields", row)
				}
			}
		}
	}
	e.db.Tasks[2].Status, e.db.Tasks[2].Error = "failed", "当前审查失败"
	if k, err := e.SearchKnowledge(job.Repo, "审查未通过", "lessons", 1); err != nil || k.HistoryMatches != 0 {
		t.Fatal("older category matched a newer pair", err)
	}
	if _, err := e.SearchKnowledge(job.Repo, "", "lessons", 3); err == nil {
		t.Fatal("accepted page beyond visible count")
	}
	e.cfg.Disabled = []string{job.Repo}
	if _, err := e.SearchKnowledge(job.Repo, "", "lessons", 1); err == nil {
		t.Fatal("accepted disabled repository")
	}
}

func TestKnowledgeLessonsDetachedSnapshot(t *testing.T) {
	e, job := lessonPair(t, "测试失败")
	repo := e.cfg.Repos[0]
	titleBefore := job.Title
	e.mu.Lock()
	snapshot, ok := e.captureLesson(repo, job)
	e.mu.Unlock()
	if !ok {
		t.Fatal("no snapshot")
	}
	// Change historical and current data while the previous response is
	// scanning detached text. A new query must see only its own generation.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 31 {
			e.mu.Lock()
			path, title := "src/y", "public"
			if i%2 == 0 {
				path, title = "src/other", "restricted"
			}
			job.Title, job.Files[0] = title, path
			e.db.History[job.ID][0].Files[0] = path
			job.Logs[0].Message = "ordinary"
			if i%2 == 0 {
				job.Logs[0].Message = "password: example-only"
			}
			e.mu.Unlock()
		}
	}()
	defer func() { <-done }()
	for range 30 {
		k, err := e.SearchKnowledge(repo.Name, "", "lessons", 1)
		if err != nil || k.HistoryMatches != len(k.History) || len(k.History) > 0 && k.History[0].Title == "restricted" {
			t.Fatal("mixed task generations", k, err)
		}
		if !snapshot.visible(repo) || snapshot.row.Title != titleBefore || !slices.Equal(snapshot.row.Files, []string{"src/y"}) {
			t.Fatal("snapshot shared the mutable task")
		}
	}
	<-done
	if !snapshot.visible(repo) || snapshot.row.Files[0] != "src/y" {
		t.Fatal("later edits changed detached paths or text")
	}
}
