package pilot

import (
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Attempt history is bounded independently of tasks. A later full retry
// must not rely on a surviving history row (or on an unarchived draft).
func restartForReviewPhaseRetry(t *testing.T, e *Engine, task *Task) *Engine {
	t.Helper()
	delete(e.db.History, task.ID)
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.step(t.Context()) || x.find(task.ID).Status != "failed" {
		t.Fatal("restart dispatched without consent")
	}
	if err := x.Action(task.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestReviewRetryPhaseAfterRestart(t *testing.T) {
	for _, failure := range []string{"seat", "service"} {
		for _, draft := range []string{"saved", "archive-restore", "invalid-base"} {
			for _, phase := range []string{"first", "repair"} {
				t.Run(failure+"/"+draft+"/"+phase, func(t *testing.T) {
					checkReviewRetryPhase(t, failure, draft, phase)
				})
			}
		}
	}
}

func checkReviewRetryPhase(t *testing.T, failure, draft, phase string) {
	policy := strings.Replace(reviewPolicy, `"workflow":`, `"model_concurrency":1,"workflow":`, 1)
	e, repo, m := startReview(t, policy)
	task := e.db.Tasks[0]
	wantRole := "QA"
	if phase == "repair" {
		// Produce actual feedback before a later, unrelated outage.
		m.unavailable, m.bad = false, "refusal"
		if !e.step(t.Context()) || task.Status != "queued" || !strings.Contains(task.Feedback, "logic bug") {
			t.Fatal("missing initial refusal", task.Status, task.Error)
		}
		task.Next = time.Time{}
		m.bad = ""
		wantRole = "repair"
	}
	before := task.Feedback
	if draft == "invalid-base" {
		repo.sha = strings.Repeat("0", 40)
	}
	m.unavailable = failure == "service"
	if failure == "seat" {
		runWithOccupiedSeat(t, e, "review")
	} else if !e.step(t.Context()) {
		t.Fatal("missing review")
	}
	_, retained := e.db.ReviewCandidates[task.ID]
	if task.Status != "failed" || task.Feedback != before || retained != (draft != "invalid-base") || len(repo.publications) != 0 {
		t.Fatal("wrong review stop", task.Status, task.Error, retained)
	}
	if draft == "archive-restore" {
		for _, action := range []string{"archive", "restore"} {
			if err := e.Action(task.ID, action); err != nil {
				t.Fatal(err)
			}
		}
		if len(e.db.ReviewCandidates) != 0 {
			t.Fatal("archive retained the draft")
		}
	}
	repo.sha = reviewBase
	x := restartForReviewPhaseRetry(t, e, task)
	x.forge, x.models = repo, &interleavedIssue{recorder: repo.recorder}
	task = x.find(task.ID)
	plan := readDispatchPlan(t, requireQueueDetail(t, x, task, "ready"))
	if task.Feedback != before || plan.Repair != (phase == "repair") || plan.ReviewOnly || len(x.db.ReviewCandidates) != 0 {
		t.Errorf("full retry changed phase or instructions: repair=%t feedback=%q want=%q", plan.Repair, task.Feedback, before)
	}
	want := agent.Task{Feedback: before}
	want.IncludePreviousAttempt(task.Diff)
	previousCalls := len(task.Calls)
	if !x.step(t.Context()) || task.Status != "pr_open" || len(repo.publications) != 1 || len(repo.requested) != 1 {
		t.Fatal("expected one full retry", task.Status, task.Error)
	}
	if got := repo.requested[0].Feedback; got != want.Feedback {
		t.Errorf("writer feedback=%q want=%q", got, want.Feedback)
	}
	var roles []string
	for _, rec := range task.Calls[previousCalls:] {
		if rec.Stage == "review" {
			roles = append(roles, rec.Name)
		}
	}
	if !slices.Equal(roles, []string{"审查", wantRole}) {
		t.Errorf("published after reviewers %v, wanted 审查 and %s", roles, wantRole)
	}
	callSnapshot(t, x)
}

func TestReviewRetryPhaseExistingPR(t *testing.T) {
	e, f, task := queuedCorrection(t)
	applyPolicy(t, e, `{"model_concurrency":1,"agents":{"reviewer":{"model":"review"},"specialists":[{"name":"RepairChecks","enabled":true,"stage":"review","model":"second","when":"repair"}]}}`)
	before, number := task.Feedback, task.Number
	runWithOccupiedSeat(t, e, "review")
	if task.Status != "failed" || before == "" || before != task.Feedback || !strings.Contains(task.Error, "并发名额超时") || len(e.db.ReviewCandidates) != 0 {
		t.Fatal("unexpected existing PR stop", task.Status, task.Error, task.Feedback)
	}
	// An open PR supplies no new instructions that might mask the loss of
	// the original ones. The manual retry is still allowed to update it.
	f.status = taskSignal(task, "open", "")
	x := restartForReviewPhaseRetry(t, e, task)
	x.forge, x.models = f, f
	task = x.find(task.ID)
	if task.Feedback != before || !task.ManualRepair {
		t.Errorf("manual PR retry feedback=%q want=%q", task.Feedback, before)
	}
	want := agent.Task{Feedback: before}
	want.IncludePreviousAttempt(task.Diff)
	prev := len(f.requested)
	if !x.step(t.Context()) || task.Status != "pr_open" || task.Number != number || len(f.requested) != prev+1 || len(f.publications) != 2 ||
		len(task.Calls) == 0 || task.Calls[len(task.Calls)-1].Name != "RepairChecks" {
		t.Fatal("existing PR repair did not complete", task.Status, task.Error)
	}
	if got := f.requested[prev].Feedback; got != want.Feedback {
		t.Errorf("PR writer feedback=%q want=%q", got, want.Feedback)
	}
	callSnapshot(t, x)
}
