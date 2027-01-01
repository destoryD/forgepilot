package pilot

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func TestUnpublishedReviewManualRetry(t *testing.T) {
	for _, phase := range []string{"first", "repair", "existing PR"} {
		for _, stop := range []string{"shutdown", "snapshot", "expired"} {
			t.Run(phase+"/"+stop, func(t *testing.T) {
				checkUnpublishedReviewRetry(t, phase, stop)
			})
		}
	}
}

func TestUnpublishedReviewRetryPrivacy(t *testing.T) {
	e, _ := liveHarness(t)
	const marker = "fixture-model-key-after-restart"
	e.providerKeys = map[string]string{"fixture": marker}
	task := Task{Status: "failed", Attempt: 2, Error: unverifiedReviewStop,
		Calls: []CallRecord{{Attempt: 2, Stage: "review", Status: "ok"}}}
	for _, text := range []string{"check " + marker, "token=example"} {
		task.Feedback = text
		if e.retryFeedback(&task) != privateText {
			t.Fatal("sensitive feedback should be hidden")
		}
	}
	task.Feedback = "keep feedback"
	task.Calls[0].Attempt--
	if e.retryFeedback(&task) != task.Error {
		t.Fatal("older receipts cannot classify this stop")
	}
}

func TestUnpublishedReviewRetryScope(t *testing.T) {
	e, f, task := queuedCorrection(t)
	task.Max = task.Attempt + 1
	check := e.test
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return errUnpublishedReview.Error(), errors.New("test fixture failed")
	}
	if !e.step(t.Context()) || task.Status != "failed" {
		t.Fatal("missing ordinary test failure", task.Status)
	}
	// An older successful review and a matching string inside test output
	// must not suppress genuine test diagnostics on the next manual retry.
	failure := task.Error
	e.test, f.status = check, taskSignal(task, "open", "")
	if err := e.Action(task.ID, "retry"); err != nil || task.Feedback != failure {
		t.Fatal("ordinary failure not transferred", task.Feedback, err)
	}
	want := agent.Task{Feedback: failure}
	want.IncludePreviousAttempt(task.Diff)
	n := len(f.requested)
	if !e.step(t.Context()) || task.Status != "pr_open" || len(f.requested) != n+1 ||
		f.requested[n].Feedback != want.Feedback {
		t.Fatal("ordinary retry lost test feedback", task.Status)
	}
}

func checkUnpublishedReviewRetry(t *testing.T, phase, stop string) {
	var e *Engine
	var f *recorder
	if phase == "existing PR" {
		e, f, _ = queuedCorrection(t)
	} else {
		e, f = liveHarness(t)
	}
	task := e.db.Tasks[0]
	if phase == "repair" {
		f.reject = true
		repeatStep(t, e, task, "queued", 1)
		f.reject, task.Next = false, time.Time{}
	}
	applyPolicy(t, e, `{"agents":{"repair":{"enabled":true,"model":"repair"},"specialists":[
		{"name":"QA","enabled":true,"when":"first","stage":"review"},
		{"name":"Fix","enabled":true,"when":"repair","stage":"review"}]}}`)
	before, n, prior := task.Feedback, len(task.Calls), len(f.publications)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var snapshot []byte
	e.forge = &checkedIssues{Forge: f, before: func(i int, _ *forge.Issue) error {
		if i == 4 { // after the writer and both eligible reviewers
			if stop == "expired" {
				applyPolicy(t, e, `{"workers":3}`)
			}
			snapshot = callSnapshot(t, e)
			cancel()
		}
		return nil
	}}
	if !e.step(ctx) || snapshot == nil || task.Status != "failed" || len(task.Calls) != n+3 || len(f.publications) != prior {
		t.Fatal("missed review stop", task.Status, task.Error)
	}
	if stop == "shutdown" {
		snapshot = callSnapshot(t, e)
	} else if stop == "expired" {
		db := readCallState(t, snapshot)
		db.Settings.History = nil
		snapshot = encodeCallState(t, db)
	}
	x, _ := bootCallSnapshot(t, e, snapshot)
	got := x.find(task.ID)
	if got.Status != "failed" || got.Feedback != before || got.Cost != task.Cost || x.db.Spent != e.db.Spent ||
		!slices.Equal(got.Calls, task.Calls) || x.step(t.Context()) {
		t.Fatal("review stop lost feedback, repeated work or changed costs", got.Status)
	}
	// A later manual retry must also work after attempt history eviction.
	y := restartForReviewPhaseRetry(t, x, got)
	queued := y.find(task.ID)
	plan := readDispatchPlan(t, requireQueueDetail(t, y, queued, "ready"))
	if plan.Repair != (phase != "first") || plan.ReviewOnly {
		t.Errorf("incorrect retry plan for %s", phase)
	}
	if queued.Feedback != before || queued.Cost != task.Cost || y.db.Spent != e.db.Spent {
		t.Errorf("retry feedback=%q want=%q", queued.Feedback, before)
	}
	remote := &recorder{}
	if phase == "existing PR" {
		remote.status = taskSignal(queued, "open", "")
	}
	y.forge, y.models = remote, remote
	want := agent.Task{Feedback: before}
	want.IncludePreviousAttempt(queued.Diff)
	if !y.step(t.Context()) || queued.Status != "pr_open" || len(remote.publications) != 1 ||
		len(remote.requested) != 1 || len(queued.Calls) != n+6 || queued.Cost <= task.Cost || queued.Cost != y.db.Spent {
		t.Fatal("expected one new attempt", queued.Status, queued.Error)
	}
	if remote.requested[0].Feedback != want.Feedback || remote.publications[0].ExpectedPR != task.Number {
		t.Error("writer received wrong instructions or targeted a different PR")
	}
	for i, c := range queued.Calls[n+3:] {
		if c.Name != task.Calls[n+i].Name {
			t.Errorf("role %d = %s want %s", i, c.Name, task.Calls[n+i].Name)
		}
	}
}
