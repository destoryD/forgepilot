package pilot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func TestWorkflowLimitsAndBackoff(t *testing.T) {
	var legacy *Workflow
	if got := legacy.effective(); got != (Workflow{RetryDelay: 5, RetryCap: 320, ScanTimeout: 180, PollTimeout: 45, TestTimeout: 900}) || legacy.branch("id") != "forgepilot/id" || legacy.prefix() != "" || legacy.suffix() != "" {
		t.Fatalf("changed default behavior: %+v", got)
	}
	w := Workflow{RetryDelay: 7, RetryCap: 23}
	for i, want := range []time.Duration{7, 14, 23, 23} {
		if w.delay(i+1) != want*time.Second {
			t.Fatalf("retry %d: %v", i+1, w.delay(i+1))
		}
	}
	if legacy.delay(1) != 5*time.Second || legacy.delay(999) != 320*time.Second {
		t.Fatal("legacy retry backoff")
	}
	e := offline(t)
	for _, bad := range []string{
		`{"retry_delay_seconds":10,"retry_cap_seconds":9}`,
		`{"retry_delay_seconds":0,"retry_cap_seconds":1}`,
		`{"scan_timeout_seconds":221}`,
		`{"poll_timeout_seconds":121}`,
		`{"test_timeout_seconds":901}`,
		`{"scan_limit":-1}`,
		`{"branch_group":"../escape"}`,
		`{"pr_title_prefix":"one\ntwo"}`,
		`{"pr_body_suffix":"unexpected\u0000byte"}`,
	} {
		if err := e.UpdateSettings(policyPatch(t, e, `{"workflow":`+bad+`}`)); err == nil || e.cfg.Workflow != nil {
			t.Fatalf("unsafe workflow accepted: %s", bad)
		}
	}
}

type workflowForge struct {
	Forge
	scan, poll time.Time
}

func (f *workflowForge) CheckIssue(ctx context.Context, repo, label string, number int) (forge.Issue, error) {
	switch number {
	case 10:
		return forge.Issue{Number: 10, Title: "second"}, nil
	case 11:
		return forge.Issue{Number: 11, Title: "third"}, nil
	}
	return f.Forge.CheckIssue(ctx, repo, label, number)
}

func (f *workflowForge) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	f.scan, _ = ctx.Deadline()
	issues, err := f.Forge.Issues(ctx, repo, label)
	return append(issues, forge.Issue{Number: 10, Title: "second"}, forge.Issue{Number: 11, Title: "third"}), err
}
func (f *workflowForge) Status(ctx context.Context, repo string, number int) (forge.Status, error) {
	f.poll, _ = ctx.Deadline()
	return f.Forge.Status(ctx, repo, number)
}

func TestWorkflowScanPublishAndSync(t *testing.T) {
	t.Run("independent", func(t *testing.T) { testWorkflowScanPublishAndSync(t, false) })
	t.Run("overlap", func(t *testing.T) { testWorkflowScanPublishAndSync(t, true) })
}

func testWorkflowScanPublishAndSync(t *testing.T, overlap bool) {
	e, f := liveHarness(t)
	ctx := t.Context()
	gh := &workflowForge{Forge: f}
	e.forge = gh
	test := e.test
	var check time.Time
	e.test = func(ctx context.Context, image string, argv []string, files map[string]string) (string, error) {
		check, _ = ctx.Deadline()
		return test(ctx, image, argv, files)
	}
	applyPolicy(t, e, `{"workflow":{
		"scan_limit":1,"scan_timeout_seconds":37,"poll_timeout_seconds":19,"test_timeout_seconds":51,
		"branch_group":"release_2","pr_title_prefix":" [fix] ","pr_body_suffix":" review @team ","retry_delay_seconds":13
	}}`)
	assertDeadline := func(start, got time.Time, d time.Duration) {
		t.Helper()
		if got.Before(start.Add(d)) || got.After(time.Now().Add(d)) {
			t.Fatalf("deadline %v, expected timeout %v", got, d)
		}
	}
	start := time.Now()
	// The issue loaded by liveHarness is a duplicate and must not use the limit.
	for _, want := range []int{1, 1, 0} {
		if n, err := e.Scan(ctx, "issue"); n != want || err != nil {
			t.Fatalf("added %d, want %d: %v", n, want, err)
		}
	}
	assertDeadline(start, gh.scan, 37*time.Second)
	first, second := e.db.Tasks[2], e.db.Tasks[1]
	if first.Branch != "forgepilot/"+first.ID || second.Branch != "forgepilot/release_2/"+second.ID {
		t.Fatal("branch selection should be fixed at enqueue")
	}
	start = time.Now()
	if !e.step(ctx) || len(f.publications) != 1 {
		t.Fatal("expected first pull request")
	}
	if overlap {
		if !e.step(ctx) || len(f.publications) != 1 {
			t.Fatal("second pull request must wait for overlap approval")
		}
		approveTestOverlap(t, e, second)
	} else {
		e.models = alternateWriter{f, "src/z", "new"}
		e.test = func(ctx context.Context, image string, argv []string, files map[string]string) (string, error) {
			check, _ = ctx.Deadline()
			if files["src/y"] != "old" || files["src/z"] != "new" || image != "demo" || argv[0] != "check" {
				t.Fatal("independent test input")
			}
			return "", nil
		}
	}
	if !e.step(ctx) || len(f.publications) != 2 {
		t.Fatal("expected two published pull requests")
	}
	assertDeadline(start, check, 51*time.Second)
	pub := f.publications[1]
	if pub.Branch != second.Branch || pub.Title != "[fix] #10 second" || !strings.HasSuffix(pub.Body, "\n\nreview ＠team") || strings.Contains(pub.Body, "@") {
		t.Fatalf("unexpected pull request %+v", pub)
	}
	f.status = taskSignal(second, "changes_requested", "check y")
	start = time.Now()
	if err := e.SyncPRs(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	assertDeadline(start, gh.poll, 19*time.Second)
	if overlap {
		// Approved publication has a separate dispatch, so backoff doubles.
		assertDeadline(start, second.Next, 26*time.Second)
	} else {
		assertDeadline(start, second.Next, 13*time.Second)
	}
	if first.Status != "pr_open" || second.Status != "queued" || !strings.Contains(second.Feedback, "check y") {
		t.Fatalf("sync affected wrong task: %s, %s", first.Status, second.Status)
	}
}

func TestWorkflowManualHandlingByTrigger(t *testing.T) {
	for _, tc := range []struct{ setting, state, other string }{
		{"manual_ci", "failed", "conflict"},
		{"manual_review", "changes_requested", "failed"},
		{"manual_conflict", "conflict", "changes_requested"},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			e, f := liveHarness(t)
			ctx := t.Context()
			if !e.step(ctx) || len(f.publications) != 1 {
				t.Fatal("publish")
			}
			task := e.db.Tasks[0]
			applyPolicy(t, e, fmt.Sprintf(`{"workflow":{"%s":true}}`, tc.setting))
			// An unrelated trigger must still repair the existing PR.
			f.status = taskSignal(task, tc.other, "retry")
			e.poll(ctx)
			if task.Status != "queued" {
				t.Fatalf("unrelated trigger stopped: %s", task.Error)
			}
			task.Next = time.Time{}
			if !e.step(ctx) || len(f.publications) != 2 || f.publications[1].ExpectedHead != "head" || e.db.PRs != 1 {
				t.Fatal("repair did not update existing PR")
			}
			f.status = taskSignal(task, tc.state, "operator action")
			e.poll(ctx)
			if task.Status != "failed" || !strings.Contains(task.Error, "operator action") || task.Attempt >= task.Max || e.step(ctx) {
				t.Fatalf("expected manual intervention: %+v", task)
			}
		})
	}
}
