package pilot

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// A rescan must never start a second branch for an existing draft.
// Model calls are simulated even though all fixtures use live-mode policy.
func cancelRepair(t *testing.T, e *Engine, f *recorder, task *Task) {
	t.Helper()
	if !e.step(t.Context()) || task.Status != "pr_open" || task.Number == 0 {
		t.Fatal("missing published draft")
	}
	f.status = forge.Status{RepoID: 17, PRID: 123, State: "failed", HeadSHA: task.Head, BaseRef: task.Base, HeadRef: task.Branch, Feedback: "CI failure"}
	if err := e.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "queued" {
		t.Fatal("expected queued correction", err)
	}
	if err := e.Action(task.ID, "cancel"); err != nil || task.Status != "cancelled" || task.ApprovalID != "" || len(e.db.Pending) != 0 {
		t.Fatal("failed to cancel correction", err)
	}
}

func expectIssueHeld(t *testing.T, e *Engine, task *Task) {
	t.Helper()
	if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 0 {
		t.Errorf("rescan recreated cancelled task: new=%d err=%v", n, err)
	}
	if err := e.Create(task.Repo, strings.ToUpper(task.Title), " \r\n"+task.Description+" "); !errors.Is(err, duplicate) {
		t.Errorf("accepted manual copy of a protected task: %v", err)
	}
}

func TestCancelledPublishedCorrectionRetainsBranch(t *testing.T) {
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	cancelRepair(t, e, f, task)
	expectIssueHeld(t, e, task)
	if err := e.Action(task.ID, "archive"); err != nil {
		t.Fatal(err)
	}
	x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
	job := x.find(task.ID)
	xf.status = taskSignal(job, "open", "")
	expectIssueHeld(t, x, job)
	if x.db.Today != 1 || x.db.PRs != 1 || x.step(t.Context()) || len(xf.requested) != 0 || len(xf.publications) != 0 {
		t.Fatal("restart created new work for an existing draft")
	}
	if x.Action(job.ID, "restore") != nil || x.Action(job.ID, "retry") != nil || !x.step(t.Context()) {
		t.Fatal("original correction not retryable")
	}
	if len(xf.publications) != 1 || len(xf.requested) != 1 || xf.publications[0].Branch != task.Branch || xf.publications[0].ExpectedHead != task.Head || xf.publications[0].ExpectedPR != task.Number || x.db.PRs != 1 {
		t.Fatal("manual retry lost original branch or PR identity")
	}
}

// A complete status line followed by a failed body read is an uncertain
// generation. Cancel and scan before the attempted settlement, then restore
// both the in-flight and the settled snapshots.
type cancelledResponseBody struct{ cancel func() }

func (b cancelledResponseBody) Read([]byte) (int, error) { b.cancel(); return 0, io.ErrUnexpectedEOF }
func (cancelledResponseBody) Close() error               { return nil }

func TestCancelledAmbiguousGenerationSurvivesRescan(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	var inFlight []byte
	count := 0
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: settingsTransport(func(req *http.Request) (*http.Response, error) {
		count++
		if req.Method != "POST" || count > 1 {
			t.Fatal("unexpected model invocation")
		}
		return &http.Response{StatusCode: 200, Body: cancelledResponseBody{func() {
			if err := e.Action(task.ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			inFlight = callSnapshot(t, e)
			expectIssueHeld(t, e, task)
		}}}, nil
	})}}
	if !e.step(t.Context()) || count != 1 || task.Status != "cancelled" || task.Cost <= 0 || len(task.Calls) != 1 || !task.Calls[0].Estimated {
		t.Fatal("missing uncertain payment")
	}
	expectIssueHeld(t, e, task)
	for _, raw := range [][]byte{inFlight, callSnapshot(t, e)} {
		x, xf := bootCallSnapshot(t, e, raw)
		old := x.find(task.ID)
		expectIssueHeld(t, x, old)
		if x.db.Spent != task.Cost || x.db.Today != 1 || x.step(t.Context()) || len(xf.requested) != 0 {
			t.Fatal("cancelled uncertain generation restarted or doubled")
		}
		if x.Action(task.ID, "retry") != nil || !x.step(t.Context()) || len(xf.requested) != 1 || len(xf.publications) != 1 || xf.publications[0].Branch != task.Branch {
			t.Fatal("missing explicit retry path")
		}
	}
}

func TestCancelledPublishedSyncIsReadOnlyUntilTerminal(t *testing.T) {
	for _, outcome := range []string{"closed", "merged"} {
		t.Run(outcome, func(t *testing.T) {
			e, f := liveHarness(t)
			task := e.db.Tasks[0]
			cancelRepair(t, e, f, task)
			original := digest(e.db)
			for _, state := range []string{"open", "failed", "changes_requested", "conflict"} {
				f.status.State = state
				if err := e.SyncPRs(t.Context(), task.ID); err != nil || digest(e.db) != original || e.step(t.Context()) {
					t.Fatalf("sync restarted cancelled correction on %s: %v", state, err)
				}
			}
			good := f.status
			good.State = outcome
			for i := range 3 {
				f.status = good
				switch i {
				case 0:
					f.status.HeadSHA = "foreign"
				case 1:
					f.status.BaseRef = ""
				case 2:
					f.status.HeadRef = "wrong"
				}
				if err := e.SyncPRs(t.Context(), task.ID); err == nil || digest(e.db) != original {
					t.Fatal("unverified terminal transition")
				}
			}
			f.status = good
			e.cfg.Repos[0].Paths = []string{"src/elsewhere/"}
			if e.SyncPRs(t.Context(), task.ID) == nil || digest(e.db) != original {
				t.Fatal("hidden task synchronized")
			}
			e.cfg.Repos[0].Paths = []string{"src/"}
			e.cfg.Disabled = []string{task.Repo}
			if e.SyncPRs(t.Context(), task.ID) == nil || digest(e.db) != original {
				t.Fatal("disabled repository synchronized")
			}
			e.cfg.Disabled = nil
			e.poll(t.Context())
			if task.Status != outcome || len(f.publications) != 1 || len(f.requested) != 1 || e.step(t.Context()) {
				t.Fatal("failed to recognize a verified terminal PR")
			}
		})
	}
}

type cancelledSyncFixture struct {
	*recorder
	change func()
}

func (f cancelledSyncFixture) Status(ctx context.Context, repo string, n int) (forge.Status, error) {
	f.change()
	return f.recorder.Status(ctx, repo, n)
}

func TestCancelledSyncCannotOverwriteNewerDecision(t *testing.T) {
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	cancelRepair(t, e, f, task)
	f.status.State = "merged"
	e.forge = cancelledSyncFixture{f, func() {
		if e.Action(task.ID, "retry") != nil || e.Action(task.ID, "cancel") != nil {
			t.Fatal("failed to supersede sync")
		}
	}}
	if e.SyncPRs(t.Context(), task.ID) != nil || task.Status != "cancelled" {
		t.Fatal("stale sync overwrote a newer decision")
	}
}

func TestCancelledManualKeyProtectionAndEmptyCancellation(t *testing.T) {
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	task := addManual(t, e, "One Draft")
	cancelRepair(t, e, f, task)
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if err := x.Create(task.Repo, " one DRAFT ", "different body"); !errors.Is(err, duplicate) {
		t.Fatal("lost manual title key", err)
	}
	input := BulkTaskRequest{Items: []BulkTaskItem{{Repo: task.Repo, Title: "one draft"}, {Repo: task.Repo, Title: "other"}}, SkipDuplicates: true, IdempotencyKey: "cancel-regression-request"}
	pre, err := x.BulkTasks(AdminEntry(), input, true)
	if err != nil || !pre.Ready || pre.Skipped != 1 || pre.Items[0].Status != "existing" || pre.Items[0].TaskID != task.ID {
		t.Fatal("bulk preview lost draft identity", err)
	}
	input.PreviewID = pre.PreviewID
	got, err := x.BulkTasks(AdminEntry(), input, false)
	if err != nil || got.Created != 1 || got.Items[0].TaskID != task.ID {
		t.Fatal("second draft admitted", err)
	}
	y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
	replay, err := y.BulkTasks(AdminEntry(), input, false)
	if err != nil || !replay.Replayed || replay.Items[0].TaskID != task.ID {
		t.Fatal("bulk replay failed after restart", err)
	}
	fresh := addManual(t, y, "unpaid task")
	if y.Action(fresh.ID, "cancel") != nil || y.Create(fresh.Repo, fresh.Title, "new") != nil {
		t.Fatal("unclaimed cancellation stopped intentional recreation")
	}
}

func TestCancelledIssueCopyIsNotAManualReceipt(t *testing.T) {
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	cancelRepair(t, e, f, task)
	input := BulkTaskRequest{Items: []BulkTaskItem{{Repo: task.Repo, Title: task.Title, Description: task.Description}, {Repo: task.Repo, Title: "unrelated"}}, SkipDuplicates: true, IdempotencyKey: "counterpart-batch"}
	pre, err := e.BulkTasks(AdminEntry(), input, true)
	if err != nil || pre.Ready || pre.Items[0].Status != "invalid" || pre.Items[0].TaskID != "" {
		t.Fatal("non-manual duplicate leaked into bulk receipt")
	}
	if _, err = e.BulkTasks(AdminEntry(), input, false); err == nil || len(e.db.BulkReceipts) != 0 || e.db.Today != 1 {
		t.Fatal("partial admission of invalid batch")
	}
	input.Items[0].Description = "Different work"
	if res, err := e.BulkTasks(AdminEntry(), input, false); err != nil || res.Created != 2 {
		t.Fatal("blocked independent manual work", err)
	}
	callSnapshot(t, e)
}

func TestCancelledGoalWaitsForVerifiedMerge(t *testing.T) {
	e, f := liveHarness(t)
	if e.Action(e.db.Tasks[0].ID, "cancel") != nil {
		t.Fatal("fixture cancellation")
	}
	req := GoalRequest{Repo: "demo/checkout", Title: "goal", Steps: []GoalStep{{Title: "first"}, {Title: "next", DependsOn: []int{1}}}}
	if _, _, err := e.CreateGoal(req); err != nil {
		t.Fatal(err)
	}
	steps := e.GoalBoard().Goals[0].Steps
	first, next := e.find(steps[0].ID), e.find(steps[1].ID)
	cancelRepair(t, e, f, first)
	e.poll(t.Context())
	if e.step(t.Context()) || next.Attempt != 0 || e.GoalBoard().Goals[0].Blocked != 2 {
		t.Fatal("downstream step escaped cancellation")
	}
	f.status.State = "merged"
	e.poll(t.Context())
	if first.Status != "merged" || !e.step(t.Context()) || next.Attempt != 1 || len(f.requested) != 2 {
		t.Fatal("verified merge did not release dependency")
	}
	callSnapshot(t, e)
}

func TestCancelledBeforeBillingHoldsKeyOnlyWhileDraining(t *testing.T) {
	e, f := liveHarness(t)
	ctx, job := callJob(t, e)
	if err := e.Action(job.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	expectIssueHeld(t, e, &job)
	e.work(t.Context(), ctx, job)
	if e.db.Spent != 0 || len(f.requested) != 0 || len(f.publications) != 0 {
		t.Fatal("cancelled before submission but performed work")
	}
	if n, err := e.Scan(t.Context(), "issue"); n != 1 || err != nil {
		t.Fatal("unbilled task did not release its identity", n, err)
	}
}

func TestCancelledPaidWorkWithoutPRKeepsKeyAcrossDays(t *testing.T) {
	e, f := liveHarness(t)
	first := e.db.Tasks[0]
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		if err := e.Action(first.ID, "cancel"); err != nil {
			t.Fatal(err)
		}
		return "", nil
	}
	if !e.step(t.Context()) || first.Status != "cancelled" || first.Cost <= 0 || len(first.Calls) != 1 || first.Calls[0].Estimated || len(f.publications) > 0 {
		t.Fatal("missing paid cancellation")
	}
	e.db.Day = "2000-01-01"
	expectIssueHeld(t, e, first)
	if e.db.Today != 0 || e.db.Spent != 0 || e.step(t.Context()) {
		t.Fatal("daily reset lost lifetime payment protection")
	}
	if err := e.Decide(first.ID, "outdated", "approve", ""); err == nil || len(e.db.Pending) > 0 {
		t.Fatal("approved cancelled work")
	}
}

func TestCancelledManualCopyRetryConflictAndScope(t *testing.T) {
	e, f := liveHarness(t)
	source := e.db.Tasks[0]
	// A manual copy from before the source acquired its PR.
	if err := e.Create(source.Repo, source.Title, source.Description); err != nil {
		t.Fatal(err)
	}
	copyID := e.db.Tasks[0].ID
	if e.Action(copyID, "cancel") != nil {
		t.Fatal("cancel fixture")
	}
	cancelRepair(t, e, f, source)
	if !errors.Is(e.Action(copyID, "retry"), duplicate) || !errors.Is(e.Batch([]string{copyID, source.ID}, "retry"), duplicate) {
		t.Fatal("retried a cancelled duplicate of an existing draft")
	}
	e.cfg.Repos[0].Paths = []string{"src/restricted/"}
	if e.sameCopyDescription(source, source.Description) || e.SyncPRs(t.Context(), source.ID) == nil {
		t.Fatal("copy comparison or sync consulted hidden content")
	}
	e.cfg.Repos[0].Paths = []string{"src/"}
	if e.Action(source.ID, "retry") != nil {
		t.Fatal("original cannot retry")
	}
}
