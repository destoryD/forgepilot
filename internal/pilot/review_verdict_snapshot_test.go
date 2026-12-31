package pilot

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// preparePublication has recorded the successful verdict but cannot register
// the patch under a tighter policy. A concurrent settings save can reach disk
// after execute releases the lock and before work finalizes the failed attempt.
func TestReviewSuccessSnapshotBeforeFailureSettlement(t *testing.T) {
	e, f := liveHarness(t)
	e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","max_files":1}]}`)
		return "", nil
	}
	ctx, job := callJob(t, e)
	var res result
	err := e.execute(ctx, job, &res)
	if err == nil || !res.permanent || !strings.Contains(err.Error(), "补丁限制已收紧") || len(f.publications) != 0 {
		t.Fatal("expected a permanent pre-journal policy stop", err)
	}
	// A real independent writer, not a hand-edited review record.
	applyPolicy(t, e, `{"workers":3}`)
	raw := callSnapshot(t, e)
	db := readCallState(t, raw)
	before := db.Tasks[0]
	records := db.History[job.ID]
	a := records[len(records)-1]
	if before.Status != "reviewing" || a.Status != "reviewing" || a.Review == "" || a.Failure != "" ||
		!a.Finished.IsZero() || a.Calls != 2 || a.Cost <= 0 || len(db.Pending)+len(db.Inflight) != 0 {
		t.Fatalf("missed the verdict before settlement: task=%s attempt=%+v", before.Status, a)
	}
	if err := CheckReviewCompletion("live", bytes.NewReader(raw)); err != nil {
		t.Error("offline check missed a completed review", err)
	}
	x, next := bootCallSnapshot(t, e, raw)
	got := x.find(job.ID)
	status := got.Status
	if x.step(t.Context()) || status != "failed" || !strings.Contains(got.Error, "手动重试") ||
		len(next.requested)+len(next.publications) != 0 || len(got.Calls) != len(before.Calls) ||
		got.Cost != before.Cost || x.db.Spent != db.Spent {
		t.Fatalf("recovered=%s extra calls=%d cost increased=%t publications=%d", status,
			len(got.Calls)-len(before.Calls), got.Cost > before.Cost, len(next.publications))
	}

	// The same interruption after an explicit cancellation must stay cancelled.
	if err := e.Action(job.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	cancelled := callSnapshot(t, e)
	if CheckReviewCompletion("live", bytes.NewReader(cancelled)) == nil {
		t.Fatal("cancelled task incorrectly requires review recovery")
	}
	x, next = bootCallSnapshot(t, e, cancelled)
	if x.step(t.Context()) || x.find(job.ID).Status != "cancelled" || x.find(job.ID).Cost != before.Cost ||
		x.db.Spent != db.Spent || len(next.requested)+len(next.publications) != 0 {
		t.Fatal("recovery overrode an operator cancellation")
	}
}
