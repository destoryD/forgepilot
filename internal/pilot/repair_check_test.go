package pilot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func queuedCorrection(t *testing.T) (*Engine, *recorder, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "pr_open" {
		t.Fatal("missing original PR")
	}
	f.status = taskSignal(task, "failed", "prior feedback")
	if err := e.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "queued" {
		t.Fatal("repair not queued", err)
	}
	task.Next = time.Time{}
	return e, f, task
}

func TestRepairChecksBeforeSpend(t *testing.T) {
	for _, scenario := range []string{"closed", "merged", "open", "retarget", "changed-head", "missing-base", "new-base", "lost", "manual", "multi", "mergeability", "disabled", "cancel", "manual-merged"} {
		t.Run(scenario, func(t *testing.T) {
			e, f, task := queuedCorrection(t)
			before, originalPR, head := task.Cost, task.PR, task.Head
			want := "failed"
			switch scenario {
			case "open", "closed", "merged":
				want = scenario
				if scenario == "open" {
					want = "pr_open"
				}
				f.status = taskSignal(task, scenario, "")
			case "manual-merged":
				if e.Action(task.ID, "cancel") != nil || e.Action(task.ID, "retry") != nil || !task.ManualRepair {
					t.Fatal("manual intent missing")
				}
				f.status = taskSignal(task, "merged", "")
				want = "merged"
			case "retarget":
				f.status.BaseRef = "staging"
			case "changed-head":
				f.status.HeadSHA = "other"
			case "missing-base":
				f.status.BaseSHA = ""
				want = "queued"
			case "new-base":
				f.status.BaseSHA = "new"
				want = "queued"
			case "lost":
				e.forge = repairOutage{f}
				want = "queued"
			case "manual":
				applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","manual_ci":true}]}`)
			case "multi":
				applyPolicy(t, e, `{"workflow":{"manual_review":true}}`)
				f.status.ChangesRequested = true
			case "mergeability":
				applyPolicy(t, e, `{"workflow":{"manual_conflict":true}}`)
				f.status.MergeabilityUnknown = true
			case "disabled":
				e.forge = cancelledSyncFixture{f, func() { applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`) }}
			case "cancel":
				want = "cancelled"
				e.forge = cancelledSyncFixture{f, func() {
					if e.Action(task.ID, "cancel") != nil {
						t.Error("cancel")
					}
				}}
			}
			if !e.step(t.Context()) || task.Status != want || task.Cost != before || len(f.requested) != 1 || len(f.publications) != 1 || e.db.PRs != 1 || len(task.Calls) != 2 || task.Head != head || task.PR != originalPR || task.ManualRepair || len(e.db.Inflight)+len(e.db.Pending) != 0 {
				t.Fatalf("want %s, got %s, err=%s cost=%.5f models=%d", want, task.Status, task.Error, task.Cost, len(f.requested))
			}
			if err := e.validateState(); err != nil {
				t.Fatal(err)
			}
			h := e.db.History[task.ID]
			finished := want == "pr_open" || want == "closed" || want == "merged"
			if len(h) != 2 || h[1].Cost != 0 || h[1].Calls != 0 || h[1].PRRechecked != finished || finished && h[1].PR != task.Number {
				t.Fatal("incorrect accounting for PR lookup")
			}
			x := reopenPublication(t, e, f, f)
			if x.find(task.ID).Status != want || x.validateState() != nil {
				t.Fatal("recovery lost check result")
			}
		})
	}
}

type repairOutage struct{ *recorder }

func (f repairOutage) Status(context.Context, string, int) (forge.Status, error) {
	return forge.Status{}, errors.New("private response contents")
}

func TestRepairLatestFeedbackAndManualScope(t *testing.T) {
	e, f, job := queuedCorrection(t)
	f.status = taskSignal(job, "changes_requested", "new instructions")
	if !e.step(t.Context()) || job.Status != "pr_open" || len(f.requested) != 2 || !strings.Contains(f.requested[1].Feedback, "new instructions") || strings.Contains(f.requested[1].Feedback, "prior feedback") {
		t.Fatal("stale instructions")
	}
	applyPolicy(t, e, `{"workflow":{"manual_review":true}}`)
	if err := e.SyncPRs(t.Context(), job.ID); err != nil || job.Status != "failed" {
		t.Fatal(err, job.Status)
	}
	if e.Action(job.ID, "retry") != nil || !job.ManualRepair || e.Action(job.ID, "pause") != nil {
		t.Fatal("manual intent lost")
	}
	x := reopenPublication(t, e, f, f)
	got := x.find(job.ID)
	if !got.ManualRepair || !got.Paused || x.Action(job.ID, "resume") != nil || !x.step(t.Context()) || got.Status != "pr_open" || len(f.publications) != 3 || got.ManualRepair {
		t.Fatal("manual retry failed", got.Error)
	}
	if err := x.SyncPRs(t.Context(), job.ID); err != nil || got.Status != "failed" || x.step(t.Context()) {
		t.Fatal("manual override leaked")
	}
}

func TestRepairWaitRevalidation(t *testing.T) {
	t.Run("merged", func(t *testing.T) { checkRepairWait(t, false) })
	t.Run("unexplained", func(t *testing.T) { checkRepairWait(t, true) })
}

func checkRepairWait(t *testing.T, unexplained bool) {
	e, f, job := queuedCorrection(t)
	if unexplained {
		applyPolicy(t, e, manualCIWorkflow)
	}
	e.cfg.ModelConcurrency = 1
	ctx, claimed := callJob(t, e)
	r, _ := e.cfg.repo(job.Repo)
	if err := e.recheckRepair(ctx, &claimed, r, "base", &result{}); err != nil {
		t.Fatal(err)
	}
	writer := claimed.dispatch.route(true).writer
	unlock, err := e.acquireModel(ctx, claimed, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	done := make(chan error, 1)
	go func() {
		release, err := e.waitModel(ctx, claimed, writer, 5*time.Second)
		if release != nil {
			release()
		}
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		e.mu.Lock()
		waiting := e.allowance.changed != nil
		e.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not waiting for model")
		}
		time.Sleep(time.Millisecond)
	}
	if unexplained {
		f.status.CIUnexplained = true
		f.status.Feedback = "startup_failure"
	} else {
		f.status = taskSignal(job, "merged", "")
	}
	unlock()
	if err = <-done; err == nil || len(e.allowance.seats) > 0 || len(e.db.Inflight) > 0 {
		t.Fatal("stale proposal acquired slot")
	}
	if unexplained && !errors.Is(err, errUnexplainedCI) {
		t.Fatal("missing diagnostic did not trigger manual handling", err)
	}
}

func TestRepairPolicyBeforeIntentAndPublish(t *testing.T) {
	e, _, job := queuedCorrection(t)
	ctx, claimed := callJob(t, e)
	r, _ := e.cfg.repo(job.Repo)
	if err := e.recheckRepair(ctx, &claimed, r, "base", &result{}); err != nil {
		t.Fatal(err)
	}
	writer := claimed.dispatch.route(true).writer
	release, err := e.acquireModel(ctx, claimed, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	applyPolicy(t, e, `{"workflow":{"manual_ci":true}}`)
	rec := CallRecord{Attempt: claimed.Attempt, Name: writer.name, Stage: writer.stage, Provider: "default", Model: writer.profile.Model}
	if _, err = e.beginCall(ctx, claimed, "running", "should not start", rec, writer); !errors.Is(err, errRepairPolicy) || len(e.db.Inflight) != 0 {
		t.Fatal("late policy bypass before billing", err)
	}
	if err = e.preparePublication(ctx, claimed, "approved", forge.Publication{}, 1, &result{}); !errors.Is(err, errRepairPolicy) || len(e.db.Pending) != 0 {
		t.Fatal("late policy bypass before publication", err)
	}
}

func TestRepairProofValidation(t *testing.T) {
	e, f, task := queuedCorrection(t)
	task.ManualRepair = true
	if e.validateState() != nil {
		t.Fatal("invalid initial intent")
	}
	task.ManualRepair = false
	f.status = taskSignal(task, "open", "")
	if !e.step(t.Context()) || e.validateState() != nil || task.Status != "pr_open" {
		t.Fatal("expected a verified recheck")
	}
	task.ManualRepair = true
	if e.validateState() == nil {
		t.Fatal("stored a manual repair on a non-queued task")
	}
	task.ManualRepair = false
	a := &e.db.History[task.ID][1]
	a.Calls++
	if e.validateState() == nil {
		t.Fatal("model charge attached to read-only attempt")
	}
	a.Calls--
	a.PR++
	if e.validateState() == nil {
		t.Fatal("read-only attempt for a different PR")
	}
}
