package pilot

import (
	"context"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

func TestShutdownAfterReviewSnapshotLimit(t *testing.T) {
	for _, source := range []string{"snapshot-error", "last-request"} {
		t.Run(source, func(t *testing.T) {
			e, repo, m := failedReview(t)
			task := e.db.Tasks[0]
			original := digest(e.db.ReviewCandidates[task.ID])
			paid := task.Cost
			old := reviewQuote(t, e).Revision
			enqueueReview(t, e)
			e.forge = &limitedReviewRepo{reviewRepo: repo, fail: source == "snapshot-error"}

			stopAtSettlement(t, e)
			a := attemptList(t, e, task.ID, 2)[0]
			if m.tests != 1 || len(m.calls) != 4 || len(repo.publications) != 0 || len(e.db.Pending) != 0 ||
				task.Cost != paid || e.db.Spent != paid || a.Calls != 0 || a.Cost != 0 || a.ReviewSource != 1 ||
				a.Status != "failed" || a.Failure != "重审前 GitHub 限流" {
				t.Fatal("unpaid preflight was not settled as a known rate limit", task.Status, a)
			}
			c := e.db.ReviewCandidates[task.ID]
			if task.Status != "failed" || task.Attempt != 1 || !strings.Contains(task.Error, "已保留") ||
				digest(c) != original || c.AuthorizedRevision != "" {
				t.Fatalf("shutdown lost the original candidate or retained its grant: status=%s attempt=%d candidates=%d",
					task.Status, task.Attempt, len(e.db.ReviewCandidates))
			}
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.step(t.Context()) || len(f.requested) != 0 || x.db.Spent != paid || digest(x.db.ReviewCandidates[task.ID]) != original {
				t.Fatal("restart lost or automatically retried the retained patch")
			}
			if q := reviewQuote(t, x); q.Queued || q.Revision == "" || q.Revision == old {
				t.Fatal("restart did not require fresh confirmation")
			}
			if err := x.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{old, true}); err == nil {
				t.Fatal("the spent one-shot grant was accepted after restart")
			}
		})
	}
}

// Cancel the scheduler and its child before the adapter hands back either
// kind of limit. A stale reply must not restore the claimed candidate.
type interruptedPreflightRepo struct {
	*limitedReviewRepo
	stop context.CancelFunc
}

func (r *interruptedPreflightRepo) Snapshot(ctx context.Context, repo, base string) (forge.Snapshot, error) {
	snap, err := r.limitedReviewRepo.Snapshot(ctx, repo, base)
	if err != nil {
		r.stop()
	}
	return snap, err
}

func (r *interruptedPreflightRepo) RateLimit() error {
	if r.window != nil && !r.fail {
		r.stop()
	}
	return r.window
}

func TestShutdownBeforeReviewSnapshotLimit(t *testing.T) {
	for _, source := range []string{"snapshot-error", "last-request"} {
		t.Run(source, func(t *testing.T) {
			e, repo, m := failedReview(t)
			task := e.db.Tasks[0]
			paid := task.Cost
			enqueueReview(t, e)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			e.forge = &interruptedPreflightRepo{
				limitedReviewRepo: &limitedReviewRepo{reviewRepo: repo, fail: source == "snapshot-error"},
				stop:              stop,
			}
			if !e.step(ctx) || ctx.Err() == nil || task.Status != "failed" || task.Attempt != 2 ||
				len(e.db.ReviewCandidates) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 ||
				m.tests != 1 || len(m.calls) != 4 || e.reserved != 0 || task.Cost != paid || e.db.Spent != paid {
				t.Fatal("interrupted preflight returned or executed a candidate", task.Status, task.Attempt)
			}
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			if len(x.db.ReviewCandidates) != 0 || x.step(t.Context()) || len(f.requested) != 0 {
				t.Fatal("restart resurrected an interrupted candidate")
			}
		})
	}
}
