package pilot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// Both jobs have passed admission before either one reserves the last PR.
// Finish them in a fixed order with disjoint patches to avoid a file conflict.
func publicationQuotaRace(t *testing.T, retries, initialLimit int) (*Engine, *recorder, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, fmt.Sprintf(`{"daily_prs":%d,"max_retries":%d,"require_approval":false}`, initialLimit, retries))
	if err := e.Create("demo/checkout", "separate change", ""); err != nil {
		t.Fatal(err)
	}
	slow := e.db.Tasks[0]
	ctx := t.Context()
	first, a, ok := e.claim(ctx)
	if !ok {
		t.Fatal("first claim")
	}
	second, b, ok := e.claim(ctx)
	if !ok || b.ID != slow.ID || b.Max != retries+1 {
		t.Fatal("second claim")
	}
	e.work(ctx, first, a)
	if e.db.PRs != 1 || len(f.publications) != 1 || e.find(a.ID).Status != "pr_open" {
		t.Fatal("first publication")
	}
	if initialLimit > 1 {
		applyPolicy(t, e, `{"daily_prs":1}`)
	}
	quotaIndependentPatch(t, e, f)
	e.work(ctx, second, b)
	return e, f, slow
}

func quotaIndependentPatch(t *testing.T, e *Engine, f *recorder) {
	t.Helper()
	e.models = alternateWriter{f, "src/z", "independent"}
	e.test = func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if files["src/z"] != "independent" {
			t.Fatal("unexpected patch")
		}
		return "", nil
	}
}

func TestPublicationQuotaRace(t *testing.T) {
	for _, tc := range []struct{ retries, limit int }{{0, 1}, {2, 1}, {2, 2}} {
		t.Run(fmt.Sprintf("retries-%d-limit-%d", tc.retries, tc.limit), func(t *testing.T) {
			e, f, slow := publicationQuotaRace(t, tc.retries, tc.limit)
			ctx := t.Context()
			id, approval, patch := slow.ID, slow.ApprovalID, slow.JournalDigest
			paid := digest(slow.Calls)
			if slow.Status != "awaiting_approval" || approval == "" || patch != digest(e.db.Pending[id]) ||
				e.db.Pending[id].Changes["src/z"] != "independent" || len(e.db.Proofs) != 0 || slow.ReservedPR ||
				slow.Feedback != "" || slow.Error != "" || slow.Attempt != 1 || len(slow.Calls) != 2 || slow.Cost <= 0 ||
				e.db.PRs != 1 || len(f.publications) != 1 || e.step(ctx) {
				t.Fatalf("lost verified patch after %d calls: %s %s", len(slow.Calls), slow.Status, slow.Error)
			}
			log := slow.Logs[len(slow.Logs)-1].Message
			if !strings.Contains(log, "新 PR 额度") || !strings.Contains(log, "人工审批") || readTestOverlap(t, e, slow) != nil {
				t.Fatal("missing quota explanation or unrelated approval", log)
			}
			callSnapshot(t, e)
			x := reopenPublication(t, e, f, f)
			if x.find(id).ApprovalID != approval || x.Decide(id, "stale", "approve", "") == nil {
				t.Fatal("approval identity was not preserved")
			}
			if tc.limit > 1 {
				// A limit increase never authorizes the retained patch on its own.
				applyPolicy(t, x, `{"daily_prs":2}`)
				if x.step(ctx) || len(f.publications) != 1 {
					t.Fatal("limit increase bypassed manual approval")
				}
			}
			if err := x.Decide(id, approval, "approve", ""); err != nil || x.db.Proofs[id].Stage != "ready" {
				t.Fatal("approval failed", err)
			}
			if tc.limit == 1 {
				if x.step(ctx) || x.db.PRs != 1 || len(f.publications) != 1 || x.find(id).Attempt != 1 {
					t.Fatal("approval bypassed today's limit")
				}
				x.db.Day = "2000-01-01"
				if err := x.save(); err != nil {
					t.Fatal(err)
				}
			}
			y := reopenPublication(t, x, f, f)
			spent := y.db.Spent
			if !y.step(ctx) {
				t.Fatal("publication did not resume")
			}
			job := y.find(id)
			history := y.db.History[id]
			if job.Status != "pr_open" || !job.ReservedPR || y.db.PRs != tc.limit || len(f.publications) != 2 ||
				digest(f.publications[1]) != patch || digest(job.Calls) != paid || job.Cost != slow.Cost || y.db.Spent != spent ||
				len(history) != 2 || history[0].Decision != "approve" || history[0].Review == "" || !history[1].Replay ||
				history[1].Calls != 0 || history[1].Cost != 0 || len(y.db.Pending) != 0 || y.step(ctx) {
				t.Fatal("publication repeated paid work or changed the patch", job.Status, job.Error, history)
			}
			callSnapshot(t, y)
		})
	}
}

func TestPublicationQuotaReject(t *testing.T) {
	e, f, slow := publicationQuotaRace(t, 2, 1)
	approval := slow.ApprovalID
	if err := e.Decide(slow.ID, approval, "reject", "skip this change"); err != nil {
		t.Fatal(err)
	}
	e.db.Day = "2000-01-01"
	if slow.Status != "failed" || slow.JournalDigest != "" || len(e.db.Pending) != 0 ||
		e.Decide(slow.ID, approval, "approve", "") == nil || e.step(t.Context()) || len(f.publications) != 1 {
		t.Fatal("rejected patch was still eligible for publication")
	}
	callSnapshot(t, e)
}

func TestPublicationQuotaAllowsExistingPRRepair(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"daily_prs":1}`)
	ctx := t.Context()
	job := e.db.Tasks[0]
	if !e.step(ctx) || job.Status != "pr_open" {
		t.Fatal("missing original PR")
	}
	// A different task has used today's slot. This PR has no reservation.
	e.db.Day = "2000-01-01"
	e.day()
	e.db.PRs = 1
	f.status = taskSignal(job, "failed", "fix integration test")
	if err := e.SyncPRs(ctx, job.ID); err != nil || job.Status != "queued" {
		t.Fatal("repair was not queued", err)
	}
	job.Next = time.Time{}
	if !e.step(ctx) || job.Status != "pr_open" || job.ReservedPR || e.db.PRs != 1 || len(f.publications) != 2 ||
		f.publications[1].ExpectedPR != job.Number || job.ApprovalID != "" {
		t.Fatal("new PR quota blocked or charged a repair", job.Status, job.Error)
	}
	callSnapshot(t, e)
}

func approvedQuotaPair(t *testing.T, retries int) (*Engine, *recorder, *Task, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, fmt.Sprintf(`{"daily_prs":1,"max_retries":%d,"require_approval":true}`, retries))
	issue := e.db.Tasks[0]
	if !e.step(t.Context()) || issue.Status != "awaiting_approval" || e.Create(issue.Repo, "separate change", "") != nil {
		t.Fatal("first approval")
	}
	manual := e.db.Tasks[0]
	quotaIndependentPatch(t, e, f)
	if !e.step(t.Context()) || manual.Status != "awaiting_approval" || manual.Max != retries+1 {
		t.Fatal("second approval")
	}
	for _, job := range []*Task{issue, manual} {
		if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
			t.Fatal(err)
		}
	}
	return e, f, issue, manual
}

func quotaReplay(t *testing.T, e *Engine, job *Task) func() {
	t.Helper()
	sub, work, ok := e.claim(t.Context())
	if !ok || work.ID != job.ID || e.db.Proofs[job.ID].Stage != "ready" {
		t.Fatal("missing approved dispatch")
	}
	return func() { e.work(t.Context(), sub, work) }
}

func TestPublicationQuotaApprovedRace(t *testing.T) {
	for _, retries := range []int{0, 2} {
		t.Run(fmt.Sprint(retries), func(t *testing.T) {
			e, f, issue, slow := approvedQuotaPair(t, retries)
			ctx, id := t.Context(), slow.ID
			paid, spent, proof := digest(slow.Calls), e.db.Spent, e.db.Proofs[id]
			first, second := quotaReplay(t, e, issue), quotaReplay(t, e, slow)
			first()
			second()
			h := e.db.History[id]
			if slow.Status != "queued" || slow.Attempt != 1 || slow.Max != retries+2 || slow.Error != "" || slow.Feedback != "" ||
				slow.ApprovalID != "" || !slow.Next.IsZero() || slow.ReservedPR || e.db.PRs != 1 || len(f.publications) != 1 ||
				e.db.Proofs[id] != proof || digest(e.db.Pending[id]) != proof.Digest || slow.JournalDigest != proof.Digest ||
				digest(slow.Calls) != paid || e.db.Spent != spent || len(h) != 2 || h[0].Decision != "approve" ||
				!h[1].Replay || h[1].Status != "retry" || h[1].Failure != "等待新 PR 额度" || h[1].Calls != 0 || h[1].Cost != 0 || e.step(ctx) {
				t.Fatal("quota spent a publication attempt or changed the approved patch", slow.Status, slow.Error, h)
			}
			callSnapshot(t, e)
			x := reopenPublication(t, e, f, f)
			if x.step(ctx) || x.db.Proofs[id] != proof || x.db.PRs != 1 || len(f.publications) != 1 {
				t.Fatal("restart lost approval or bypassed the limit")
			}
			wantPRs := 2
			if retries == 0 {
				x.db.Day = "2000-01-01"
				wantPRs, spent = 1, 0
			} else {
				applyPolicy(t, x, `{"daily_prs":2}`)
			}
			if !x.step(ctx) {
				t.Fatal("approved patch did not resume")
			}
			job := x.find(id)
			h = x.db.History[id]
			if job.Status != "pr_open" || job.Attempt != 2 || job.Max != retries+2 || !job.ReservedPR || x.db.PRs != wantPRs ||
				len(f.publications) != 2 || digest(f.publications[1]) != proof.Digest || digest(job.Calls) != paid ||
				job.Cost != slow.Cost || x.db.Spent != spent || len(h) != 3 || !h[2].Replay || h[2].Status != "pr_open" ||
				h[2].Cost != 0 || h[2].Calls != 0 || len(x.db.Pending)+len(x.db.Proofs) != 0 || x.step(ctx) {
				t.Fatal("replay changed work or repeated charges", job.Status, job.Error, h)
			}
			callSnapshot(t, x)
		})
	}
}

func TestPublicationQuotaRechecksIssue(t *testing.T) {
	e, f, issue, manual := approvedQuotaPair(t, 0)
	reader := &checkedIssues{Forge: f}
	e.forge = reader
	id, patch, spent := issue.ID, issue.JournalDigest, e.db.Spent
	first, second := quotaReplay(t, e, issue), quotaReplay(t, e, manual)
	second()
	first()
	if issue.Status != "queued" || issue.Attempt != 1 || e.step(t.Context()) || reader.count.Load() != 1 {
		t.Fatal("Issue replay did not wait for capacity")
	}
	reader.before = func(int, *forge.Issue) error { return forge.ErrIssueChanged }
	applyPolicy(t, e, `{"daily_prs":2}`)
	if !e.step(t.Context()) || reader.count.Load() != 2 || issue.Status != "awaiting_approval" || issue.ApprovalID == "" ||
		issue.ReservedPR || e.db.PRs != 1 || digest(e.db.Pending[id]) != patch || len(e.db.Proofs) != 0 ||
		len(f.publications) != 1 || e.db.Spent != spent || e.step(t.Context()) {
		t.Fatal("a quota wait bypassed Issue reauthorization", issue.Status, issue.Error)
	}
	callSnapshot(t, e)
}

func TestPublicationQuotaUncertainWrite(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"daily_prs":1}`)
	job := e.db.Tasks[0]
	var writes int
	e.forge = &scriptedPublisher{recorder: f, publish: func(p forge.Publication, _ forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
		ref, _ := publicationStages(p)
		if err := save(ref); err != nil {
			t.Fatal(err)
		}
		writes++
		return forge.Pull{}, errors.New("response lost")
	}}
	ctx := t.Context()
	if !e.step(ctx) || job.Status != "queued" || e.db.Proofs[job.ID].Stage != "ref" {
		t.Fatal("missing uncertain write", job.Status, job.Error)
	}
	proof := e.db.Proofs[job.ID]
	e.db.Day, job.Next = "2000-01-01", time.Time{}
	sub, work, ok := e.claim(ctx)
	if !ok {
		t.Fatal("missing reconciliation attempt")
	}
	e.db.PRs = 1
	e.work(ctx, sub, work)
	if job.Status != "queued" || job.Attempt != 2 || job.Next.IsZero() || job.Feedback != errNewPRLimit.Error() ||
		e.db.Proofs[job.ID] != proof || writes != 1 {
		t.Fatal("uncertain write was treated as an unpaid preflight", job.Status, job.Error)
	}
	callSnapshot(t, e)
}
