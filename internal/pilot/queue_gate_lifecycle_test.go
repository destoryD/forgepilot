package pilot

import (
	"bytes"
	"encoding/json"
	"testing"
)

func requireQueueDetail(t *testing.T, e *Engine, task *Task, gate string) TaskView {
	t.Helper()
	before, _ := e.Changes()
	ledger := digest(e.db)
	view, err := e.TaskDetail(AdminEntry(), task.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var q queueDiagnosis
	if json.Unmarshal(view.Body, &q) != nil || q.Gate != gate || q.GitHubRetryAt != "" || q.BudgetSlot != "" {
		t.Fatalf("task %s got %+v want %q", task.Status, q, gate)
	}
	same, err := e.TaskDetail(AdminEntry(), task.ID, view.ETag)
	if err != nil || len(same.Body) != 0 || same.ETag != view.ETag {
		t.Fatal("identical diagnosis did not validate", err)
	}
	if after, _ := e.Changes(); after != before || digest(e.db) != ledger {
		t.Fatal("diagnosis changed the task or scheduler state")
	}
	return view
}

func TestQueueGateReviewAuthorization(t *testing.T) {
	e, _, m := failedReview(t)
	enqueueReview(t, e)
	task := e.db.Tasks[0]
	before := requireQueueDetail(t, e, task, "ready")
	authorized := e.db.ReviewCandidates[task.ID].AuthorizedRevision
	e.cfg.PRs++
	changed := requireQueueDetail(t, e, task, "review")
	if before.ETag == changed.ETag || authorized == "" || e.db.ReviewCandidates[task.ID].AuthorizedRevision != authorized {
		t.Fatal("stale authorization hidden or invalidated by a read")
	}
	spent, attempt, calls := e.db.Spent, task.Attempt, len(m.calls)
	if e.step(t.Context()) || task.Status != "failed" || task.Attempt != attempt || e.db.Spent != spent || len(m.calls) != calls ||
		e.db.ReviewCandidates[task.ID].AuthorizedRevision != "" {
		t.Fatal("real dispatch did not revoke stale review without charging")
	}
	requireQueueDetail(t, e, task, "")
}

func TestQueueGateApprovalReplay(t *testing.T) {
	e, f, first, second := approvedQuotaPair(t, 0)
	id := second.ID
	proof := e.db.Proofs[id]
	calls := digest(second.Calls)
	// Replaying an approval needs a PR slot, but no generation budget.
	e.cfg.Budget = e.db.Spent
	requireQueueDetail(t, e, first, "ready")
	quotaReplay(t, e, first)()
	if len(f.publications) != 1 || first.Status != "pr_open" {
		t.Fatal("first approval did not publish")
	}
	full := requireQueueDetail(t, e, second, "pr_limit")
	if e.step(t.Context()) || e.db.Proofs[id] != proof {
		t.Fatal("quota check changed approval")
	}
	e.cfg.PRs++
	available := requireQueueDetail(t, e, second, "ready")
	if available.ETag == full.ETag || !e.step(t.Context()) || second.Status != "pr_open" ||
		len(f.publications) != 2 || digest(second.Calls) != calls || e.db.Spent != e.cfg.Budget {
		t.Fatal("approval replay did not honor changed gate without a new call")
	}
	requireQueueDetail(t, e, second, "")
}

func TestQueueGateGoalMerge(t *testing.T) {
	e, f, parent, child := contextGoal(t)
	ctx := t.Context()
	requireQueueDetail(t, e, child, "dependencies")
	requireQueueDetail(t, e, parent, "ready")
	if !e.step(ctx) || parent.Status != "pr_open" || e.step(ctx) {
		t.Fatal("expected parent only", parent.Status, parent.Error)
	}
	requireQueueDetail(t, e, child, "dependencies")
	f.status = taskSignal(parent, "merged", "done")
	if err := e.SyncPRs(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	requireQueueDetail(t, e, child, "ready")
	paths := e.cfg.Repos[0].Paths
	e.cfg.Repos[0].Paths = []string{"other/"}
	blocked := requireQueueDetail(t, e, child, "goal")
	if bytes.Contains(blocked.Body, []byte("src/y")) || e.step(ctx) {
		t.Fatal("a goal outside the active scope exposed a previous file or ran")
	}
	e.cfg.Repos[0].Paths = paths
	requireQueueDetail(t, e, child, "ready")
	if !e.step(ctx) || child.Attempt != 1 {
		t.Fatal("child did not resume")
	}
}
