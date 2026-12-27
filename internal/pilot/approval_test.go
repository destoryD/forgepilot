package pilot

import (
	"strings"
	"testing"
	"time"
)

func TestApprovalReplayAndPRRevision(t *testing.T) {
	e, f := liveHarness(t)
	ctx := t.Context()
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	if !e.step(ctx) || job.Status != "awaiting_approval" || job.ApprovalID == "" || len(f.publications) > 0 || e.db.PRs != 0 || e.step(ctx) {
		t.Fatal("approval was bypassed or billed early")
	}
	first := job.ApprovalID
	if e.Decide(job.ID, "stale", "approve", "") == nil || e.Decide(job.ID, first, "reject", "") == nil || e.Action(job.ID, "retry") == nil {
		t.Fatal("invalid decision")
	}
	if err := e.Decide(job.ID, first, "reject", "needs coverage"); err != nil || job.Status != "failed" || len(e.db.Pending) != 0 {
		t.Fatal(err)
	}
	if e.Action(job.ID, "retry") != nil || !e.step(ctx) || job.Status != "awaiting_approval" || job.ApprovalID == first || !strings.Contains(f.requested[1].Feedback, "needs coverage") {
		t.Fatal(job)
	}
	if e.Decide(job.ID, first, "approve", "") == nil {
		t.Fatal("stale approval applied to a newer attempt")
	}
	second := job.ApprovalID
	applyPolicy(t, e, `{"require_approval":false}`)
	if e.step(ctx) {
		t.Fatal("disabling review auto-published")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	job = x.db.Tasks[0]
	if err = x.Decide(job.ID, second, "approve", ""); err != nil {
		t.Fatal(err)
	}
	if err = x.Decide(job.ID, second, "approve", ""); err == nil {
		t.Fatal("duplicate approval")
	}
	if err = x.Action(job.ID, "cancel"); err == nil {
		t.Fatal("cancel lost a queued publication")
	}
	applyPolicy(t, x, `{"require_approval":true}`)
	if !x.step(ctx) || job.Status != "pr_open" || x.db.PRs != 1 || len(f.publications) != 1 || len(f.requested) != 2 || f.publications[0].Changes["src/y"] != "new" {
		t.Fatal(job)
	}
	f.status.HeadSHA, f.status.State = "head", "changes_requested"
	if err = x.SyncPRs(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	job.Next = time.Time{}
	if !x.step(ctx) || job.Status != "awaiting_approval" || job.ApprovalID == second || len(f.publications) != 1 {
		t.Fatal("approval reused for subsequent revision")
	}
	if x.Decide(job.ID, job.ApprovalID, "approve", "") != nil || !x.step(ctx) || len(f.publications) != 2 || x.db.PRs != 1 || f.publications[1].ExpectedHead != "head" {
		t.Fatal(job)
	}
}
func TestApprovalRechecksPolicyAndStaleBase(t *testing.T) {
	e, f := liveHarness(t)
	ctx := t.Context()
	applyPolicy(t, e, `{"require_approval":true}`)
	e.step(ctx)
	job := e.db.Tasks[0]
	id := job.ApprovalID
	for _, v := range []string{`{"disabled_repos":["demo/checkout"]}`, `{"disabled_repos":[],"max_lines":1}`} {
		applyPolicy(t, e, v)
		if e.Decide(job.ID, id, "approve", "") == nil || job.Status != "awaiting_approval" || len(f.publications) != 0 {
			t.Fatal("new policy ignored")
		}
	}
	applyPolicy(t, e, `{"max_lines":30}`)
	pub := e.db.Pending[job.ID]
	pub.Base = "other"
	e.db.Pending[job.ID] = pub
	if e.Decide(job.ID, id, "approve", "") == nil {
		t.Fatal("accepted altered base")
	}
}
func TestApprovalDemoOffline(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	if n, err := e.ScanRepository(t.Context(), "todo", "demo/checkout"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	e.step(t.Context())
	job := e.db.Tasks[0]
	if e.Decide(job.ID, job.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || job.Status != "pr_open" || job.PR != "" || len(e.db.Pending) != 0 || e.db.PRs != 1 {
		t.Fatal(job)
	}
}
