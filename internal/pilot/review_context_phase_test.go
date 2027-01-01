package pilot

import (
	"context"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestReviewContextRetryPhaseExistingPR(t *testing.T) {
	e, f, task := queuedCorrection(t)
	const policy = `{"agents":{"specialists":[{"name":"RepairChecks","enabled":true,"stage":"review","when":"repair","context_kib":8}]}}`
	applyPolicy(t, e, policy)
	before, number := task.Feedback, task.Number
	e.models = &contextModel{recorder: f, largePatch: true}
	sandbox := e.test
	tested := false
	e.test = func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		tested = files["src/y"] == strings.Repeat("<", 1400)
		return "", nil
	}
	if !e.step(t.Context()) || !tested || task.Status != "failed" || !strings.Contains(task.Error, "上下文") ||
		before == "" || task.Feedback != before || len(e.db.ReviewCandidates) != 0 || len(f.publications) != 1 {
		t.Fatal("expected a local review stop on an existing PR", task.Status, task.Error, task.Feedback)
	}

	// An open PR with no fresh instructions must still use the original CI
	// feedback, even when no review candidate or attempt history survives.
	e.test = sandbox
	applyPolicy(t, e, strings.Replace(policy, `"context_kib":8`, `"context_kib":32`, 1))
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
	if !x.step(t.Context()) || task.Status != "pr_open" || task.Number != number || len(f.requested) != prev+1 ||
		len(f.publications) != 2 || len(task.Calls) == 0 || task.Calls[len(task.Calls)-1].Name != "RepairChecks" {
		t.Fatal("existing PR repair did not complete", task.Status, task.Error)
	}
	if got := f.requested[prev].Feedback; got != want.Feedback {
		t.Errorf("PR writer feedback or previous diff changed: got %.100q want %.100q", got, want.Feedback)
	}
	callSnapshot(t, x)
}
