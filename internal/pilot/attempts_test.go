package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func attemptList(t *testing.T, e *Engine, id string, n int) []AttemptRecord {
	t.Helper()
	v, ok := e.AttemptHistory(id)
	if !ok || len(v) != n {
		t.Fatalf("expected %d attempts, got %d, accessible=%v", n, len(v), ok)
	}
	return v
}

func TestAttemptLifecycleAndReadScope(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	attemptList(t, e, job.ID, 0)
	f.reject = true
	if !e.step(t.Context()) {
		t.Fatal("no dispatch")
	}
	first := attemptList(t, e, job.ID, 1)[0]
	if first.Status != "retry" || first.Failure != "审查未通过" || first.Attempt != 1 || first.Calls != 2 || first.Cost != job.Cost || first.Finished.Before(first.Started) || first.Summary != "fixed" || first.Diff != job.Diff || len(first.Files) != 1 {
		t.Fatalf("incomplete record %+v", first)
	}
	first.Files[0] = "mutated"
	if job.Files[0] != "src/y" || e.db.History[job.ID][0].Files[0] != "src/y" {
		t.Fatal("history references internal files")
	}
	job.Next = time.Time{}
	f.reject = false
	if !e.step(t.Context()) || job.Status != "pr_open" {
		t.Fatal("not published")
	}
	f.status = forge.Status{RepoID: 17, PRID: 123, State: "merged", HeadSHA: job.Head, BaseRef: job.Base, HeadRef: job.Branch}
	if err := e.SyncPRs(t.Context(), job.ID); err != nil || e.Action(job.ID, "archive") != nil {
		t.Fatal("archive after merge", err)
	}
	history := attemptList(t, e, job.ID, 2)
	if history[0].Status != "pr_open" || history[0].PR != 9 || history[0].Attempt != 2 || !strings.Contains(history[0].Review, "check y") || math.Abs(history[0].Cost+history[1].Cost-job.Cost) > 1e-12 {
		t.Fatalf("publication record changed after merge %+v", history)
	}
	public, err := e.View()
	if err != nil || strings.Contains(string(public), `"history"`) {
		t.Fatal("history in polling snapshot")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if got := attemptList(t, next, job.ID, 2); !reflect.DeepEqual(got, history) {
		t.Fatal("history changed on restart")
	}
	next.cfg.Repos[0].Paths = []string{"src/other"}
	attemptList(t, next, job.ID, 0)
	next.cfg.Repos[0].Paths = []string{"src/"}
	next.cfg.Disabled = []string{job.Repo}
	if _, ok := next.AttemptHistory(job.ID); ok {
		t.Fatal("history for disabled repo")
	}
	next.cfg.Disabled = nil
	next.cfg.Repos[0].Base = "changed"
	if _, ok := next.AttemptHistory(job.ID); ok {
		t.Fatal("history for changed base")
	}
	next.cfg.Repos = nil
	if _, ok := next.AttemptHistory(job.ID); ok {
		t.Fatal("history for removed repo")
	}
}

func TestAttemptApprovalAndLostResponseReplay(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	e.step(t.Context())
	if e.Decide(job.ID, "stale", "approve", "") == nil || attemptList(t, e, job.ID, 1)[0].Decision != "" {
		t.Fatal("stale approval marked")
	}
	if e.Decide(job.ID, job.ApprovalID, "reject", "private decision text") != nil || e.Action(job.ID, "retry") != nil || !e.step(t.Context()) {
		t.Fatal("reject/retry failed")
	}
	if e.Decide(job.ID, job.ApprovalID, "approve", "") != nil {
		t.Fatal("approve failed")
	}
	f.loseResponse = true
	if !e.step(t.Context()) || job.Status != "queued" {
		t.Fatal("missing retry for lost response")
	}
	h := attemptList(t, e, job.ID, 3)
	if h[2].Decision != "reject" || h[1].Decision != "approve" || h[1].Status != "awaiting_approval" || h[1].Diff == "" || h[0].Status != "retry" || !h[0].Replay || h[0].Calls != 0 || h[0].Cost != 0 {
		t.Fatal("invalid replay history")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	f.loseResponse = false
	next.db.Tasks[0].Next = time.Time{}
	if !next.step(t.Context()) {
		t.Fatal("no publication recovery")
	}
	h = attemptList(t, next, job.ID, 4)
	if h[0].Status != "pr_open" || !h[0].Replay || h[0].Calls != 0 || h[0].Cost != 0 || h[0].Diff != "" || h[0].PR != 9 || len(f.requested) != 2 || len(f.publications) != 2 {
		t.Fatal("replayed generation or duplicated replay diff")
	}
	b, _ := json.Marshal(h)
	for _, s := range []string{"private decision text", "expected behavior", "transport interrupted", "approval_id", "journal_digest", "base_sha", "original"} {
		if strings.Contains(string(b), s) {
			t.Fatal("private field copied to history")
		}
	}
}

func TestAttemptCancellationAndRestart(t *testing.T) {
	for _, mode := range []string{"cancel", "cancel-crash", "crash", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			parent, stop := context.WithCancel(t.Context())
			defer stop()
			sub, job, ok := e.claim(parent)
			if !ok {
				t.Fatal("no claim")
			}
			if a := attemptList(t, e, job.ID, 1)[0]; a.Status != "running" || !a.Finished.IsZero() {
				t.Fatal("not running")
			}
			switch mode {
			case "cancel", "cancel-crash":
				if err := e.Action(job.ID, "cancel"); err != nil {
					t.Fatal(err)
				}
				if mode == "cancel" {
					e.work(parent, sub, job)
				}
			case "shutdown":
				stop()
				e.work(parent, sub, job)
			case "crash":
				if err := e.recordCall(job.ID, CallRecord{Attempt: job.Attempt, Stage: "code", Cost: 0.01}, 0); err != nil {
					t.Fatal(err)
				}
				if err := e.stage(sub, job.ID, "testing", "started", &agent.Proposal{Summary: "preview", Changes: map[string]string{"src/y": "new"}}, "-old\n+new"); err != nil {
					t.Fatal(err)
				}
			}
			stop()
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			x, err := Open(e.defaults, f, f, e.test)
			if err != nil {
				t.Fatal(err)
			}
			defer x.Close()
			a := attemptList(t, x, job.ID, 1)[0]
			if a.Finished.IsZero() || len(f.publications) != 0 {
				t.Fatal("unfinished attempt or remote effect")
			}
			switch mode {
			case "cancel", "cancel-crash":
				if a.Status != "cancelled" || x.db.Tasks[0].Status != "cancelled" {
					t.Fatal("cancellation lost")
				}
			case "crash":
				if a.Status != "interrupted" || a.Calls != 1 || a.Cost != 0.01 || a.Summary != "preview" {
					t.Fatal("lost durable partial record")
				}
			case "shutdown":
				if a.Status != "interrupted" || x.db.Tasks[0].Attempt != 0 || !x.step(t.Context()) {
					t.Fatal("unpaid interruption consumed a task retry")
				}
				h := attemptList(t, x, job.ID, 2)
				if h[1].Attempt != h[0].Attempt || h[1].Calls != 0 || h[0].Calls != 2 {
					t.Fatal("interrupted dispatch contaminated the next one")
				}
			}
		})
	}
}

func TestAttemptPrivacyAndBounds(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return "DO_NOT_PERSIST_OUTPUT", errors.New("DO_NOT_PERSIST_ERROR")
	}
	if !e.step(t.Context()) || len(f.publications) > 0 {
		t.Fatal("unexpected publication")
	}
	first := attemptList(t, e, job.ID, 1)[0]
	if first.Calls != 1 || first.Failure != "测试失败" {
		t.Fatal("test failure misclassified")
	}
	raw, _ := json.Marshal(first)
	if strings.Contains(string(raw), "DO_NOT_PERSIST") {
		t.Fatal("raw output in history")
	}
	for i := 1; i <= attemptsPerTask+1; i++ {
		job.Updated, job.Attempt = now(), i+1
		e.beginAttempt(job)
		job.Summary = strings.Repeat("语", 300)
		job.Diff = strings.Repeat("改", 4000)
		e.stageAttempt(job, "testing", true)
		e.finishAttempt(job, errors.New("opaque raw detail"), false)
	}
	h := attemptList(t, e, job.ID, attemptsPerTask)
	if !h[0].Truncated || len(h[0].Diff) > attemptDiffLimit || len(h[0].Summary) > attemptTextLimit || !utf8.ValidString(h[0].Diff) || !utf8.ValidString(h[0].Summary) || h[len(h)-1].Attempt != 3 {
		t.Fatal("history not truncated safely")
	}
	e.beginAttempt(job)
	job.Diff = "+api_key = \"DO_NOT_STORE\""
	job.Summary = "Bearer DO_NOT_STORE"
	e.stageAttempt(job, "testing", true)
	e.finishAttempt(job, errors.New("opaque raw detail"), false)
	h = attemptList(t, e, job.ID, attemptsPerTask)
	if !h[0].Hidden || h[0].Diff != "" || h[0].Summary != "" {
		t.Fatal("sensitive patch retained")
	}
	e.beginAttempt(job)
	e.finishAttempt(job, errors.New("snapshot failed"), false)
	h = attemptList(t, e, job.ID, attemptsPerTask)
	if len(h[0].Files) != 0 || h[0].Diff != "" || h[0].Summary != "" {
		t.Fatal("stale previous proposal on a failure before patch")
	}
}

func TestAttemptGlobalPruningAndValidation(t *testing.T) {
	var e Engine
	start := now().Add(-time.Hour)
	for i := range attemptsTotal + 2 {
		tsk := &Task{ID: fmt.Sprint(i), Updated: start.Add(time.Duration(i) * time.Second), Attempt: 1, Status: "running"}
		e.db.Tasks = append(e.db.Tasks, tsk)
		e.beginAttempt(tsk)
		if i != 0 {
			tsk.Status = "failed"
			e.finishAttempt(tsk, errors.New("any"), false)
		}
	}
	if len(e.db.History) != attemptsTotal || e.openAttempt("0") == nil || len(e.db.History["1"]) != 0 || len(e.db.History["2"]) != 0 {
		t.Fatal("active or recent record evicted")
	}
	if err := e.validateAttempts(); err != nil {
		t.Fatal(err)
	}
	e.db.History["missing"] = e.db.History["3"]
	delete(e.db.History, "3")
	if e.validateAttempts() == nil {
		t.Fatal("orphan accepted")
	}
	delete(e.db.History, "missing")
	a := &e.db.History["4"][0]
	a.Files = []string{"../private"}
	if e.validateAttempts() == nil {
		t.Fatal("unsafe path accepted")
	}
	a.Files = []string{"src/y"}
	a.Diff = strings.Repeat("x", attemptDiffLimit+1)
	if e.validateAttempts() == nil {
		t.Fatal("oversize record accepted")
	}
}
