package pilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

type limitedReviewRepo struct {
	*reviewRepo
	window error
	fail   bool
}

func (r *limitedReviewRepo) RateLimit() error { return r.window }

func (r *limitedReviewRepo) Snapshot(ctx context.Context, repo, base string) (forge.Snapshot, error) {
	r.window = &forge.RateLimitError{RetryAt: now().Add(time.Minute)}
	if r.fail {
		return forge.Snapshot{}, fmt.Errorf("private-context: %w", r.window)
	}
	return r.reviewRepo.Snapshot(ctx, repo, base)
}

func TestReviewRetrySnapshotReconfirm(t *testing.T) {
	e, repo, m := failedReview(t)
	r := &limitedReviewRepo{reviewRepo: repo}
	e.forge = r
	ctx := t.Context()
	task := e.db.Tasks[0]
	original := e.db.ReviewCandidates[task.ID]
	paid := task.Cost
	for _, fail := range []bool{false, true} {
		r.fail = fail
		old := reviewQuote(t, e).Revision
		enqueueReview(t, e)
		if !e.step(ctx) || task.Status != "failed" || task.Attempt != 1 || task.Cost != paid || e.step(ctx) ||
			m.tests != 1 || len(m.calls) != 4 || len(repo.publications) != 0 || !strings.Contains(task.Error, "已保留") ||
			digest(e.db.ReviewCandidates[task.ID]) != digest(original) {
			t.Fatal("preflight consumed a grant as paid work", task.Status, task.Error)
		}
		if err := e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{old, true}); err == nil {
			t.Fatal("the original grant can be used twice")
		}
		r.window = nil
		if e.step(ctx) || reviewQuote(t, e).Queued {
			t.Fatal("cooldown expiry alone requeued a paid review")
		}
		callSnapshot(t, e)
	}
	m.unavailable = false
	e.forge = repo
	enqueueReview(t, e)
	if !e.step(ctx) || task.Status != "awaiting_approval" || task.Attempt != 2 || task.ApprovalID == "" || m.tests != 2 ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "fallback", "review", "QA"}) || len(repo.publications) != 0 {
		t.Fatal("did not review once or bypassed manual approval", task.Status, task.Error, m.calls)
	}
	h, _ := e.AttemptHistory(task.ID)
	if len(h) != 4 || h[0].Calls != 2 || h[1].Calls != 0 || h[2].Calls != 0 || h[3].Calls != 4 || h[0].ReviewSource != 1 ||
		h[1].Failure != "重审前 GitHub 限流" || h[2].Failure != h[1].Failure || h[1].Cost != 0 || h[2].Cost != 0 {
		t.Fatal("incorrect history after two deferrals", h)
	}
	callSnapshot(t, e)
}

func TestReviewRetrySnapshotExclusions(t *testing.T) {
	for _, mode := range []string{"cancel", "changed-base", "changed-diff", "changed-policy", "modified-patch", "after-test"} {
		t.Run(mode, func(t *testing.T) {
			e, repo, m := failedReview(t)
			enqueueReview(t, e)
			ctx := t.Context()
			task := e.db.Tasks[0]
			r := &limitedReviewRepo{reviewRepo: repo}
			e.forge = r
			sub, job, ok := e.claim(ctx)
			if !ok {
				t.Fatal("missing dispatch")
			}
			wantTests := 1
			switch mode {
			case "cancel":
				if err := e.Action(task.ID, "cancel"); err != nil {
					t.Fatal(err)
				}
			case "changed-base":
				repo.sha = strings.Repeat("b", 40)
			case "changed-diff":
				repo.original = "modified"
			case "changed-policy":
				r.fail = true
				e.cfg.Repos[0].Paths = []string{"other/"}
			case "modified-patch":
				r.fail = true
				job.reviewDraft.Changes["src/y"] = "unexpected"
			case "after-test":
				e.forge = repo
				m.testErr = errors.Join(errors.New("test failed"), &forge.RateLimitError{RetryAt: now().Add(time.Minute)})
				wantTests = 2
			}
			e.work(ctx, sub, job)
			if len(e.db.ReviewCandidates) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 || m.tests != wantTests ||
				task.Status != "failed" && (mode != "cancel" || task.Status != "cancelled") || len(m.calls) != 4 || task.Attempt != 2 || e.step(ctx) {
				t.Fatal("restored an ineligible candidate", task.Status, task.Error, task.Attempt, m.tests)
			}
			callSnapshot(t, e)
		})
	}
}

func TestReviewRetrySnapshotReserveCapacity(t *testing.T) {
	e, repo, _ := failedReview(t)
	otherRepo := e.cfg.Repos[0]
	otherRepo.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, otherRepo)
	first := e.db.Tasks[0]
	for i := 1; i < maxReviewCandidates; i++ {
		copy := *first
		copy.ID = fmt.Sprintf("%016x", i)
		copy.Key = digest(copy.ID)
		copy.Branch = "forgepilot/" + copy.ID
		candidate := e.db.ReviewCandidates[first.ID]
		candidate.Digest = candidate.checksum(&copy)
		e.db.ReviewCandidates[copy.ID] = candidate
		e.db.Tasks = append(e.db.Tasks, &copy)
	}
	enqueueReview(t, e)
	sub, work, ok := e.claim(t.Context())
	if !ok || len(e.db.ReviewCandidates) != maxReviewCandidates-1 {
		t.Fatal("claim")
	}
	if err := e.Create(otherRepo.Name, "concurrent change", ""); err != nil {
		t.Fatal(err)
	}
	other := e.db.Tasks[0]
	if !e.step(t.Context()) || other.Status != "failed" || !strings.Contains(other.Error, "未能保留") {
		t.Fatal("another task took the in-flight candidate's slot", other.Error)
	}
	e.forge = &limitedReviewRepo{reviewRepo: repo, fail: true}
	e.work(t.Context(), sub, work)
	if len(e.db.ReviewCandidates) != maxReviewCandidates || !e.db.ReviewCandidates[first.ID].matches(first) {
		t.Fatal("lost original candidate or exceeded storage limit")
	}
	callSnapshot(t, e)
}

func TestReviewRetrySnapshotWaitVisibility(t *testing.T) {
	e, repo, _ := failedReview(t)
	task := e.db.Tasks[0]
	r := &limitedReviewRepo{reviewRepo: repo}
	e.forge = r
	_, scoped, err := e.MintForRepos("review", "operator", 1, []string{task.Repo})
	if err != nil {
		t.Fatal(err)
	}
	_, full, err := e.MintForRepos("review-all", "operator", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	read := func(actor AccessEntry, prior string) TaskView {
		t.Helper()
		view, err := e.TaskDetail(actor, task.ID, prior)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	for _, queued := range []bool{false, true} {
		if queued {
			enqueueReview(t, e)
			e.db.Paused = true
		}
		admin := read(AdminEntry(), "")
		if bytes.Contains(admin.Body, []byte("wait_until")) {
			t.Fatal("unexpected wait")
		}
		until := now().Add(2 * time.Minute)
		r.window = &forge.RateLimitError{RetryAt: until}
		limited := read(AdminEntry(), admin.ETag)
		if limited.StateTag != admin.StateTag || limited.ETag == admin.ETag ||
			!bytes.Contains(limited.Body, []byte(`"wait_until":"`+until.UTC().Format(time.RFC3339Nano)+`"`)) ||
			bytes.Contains(limited.Body, []byte("github_retry_at")) ||
			queued != bytes.Contains(limited.Body, []byte(`"queue_gate":"paused"`)) {
			t.Fatal("review wait did not independently follow local deadline")
		}
		for _, operator := range []AccessEntry{scoped, full} {
			detail := read(operator, "")
			if !bytes.Contains(detail.Body, []byte(`"review_retry"`)) || bytes.Contains(detail.Body, []byte(`"wait_until"`)) ||
				bytes.Contains(detail.Body, []byte(`"queue_gate"`)) || bytes.Contains(detail.Body, []byte(until.UTC().Format(time.RFC3339Nano))) {
				t.Fatal("delegated access received global cooldown or lost review permission")
			}
		}
		r.window = &forge.RateLimitError{RetryAt: now().Add(-time.Second)}
		if refreshed := read(AdminEntry(), limited.ETag); refreshed.ETag != admin.ETag || !bytes.Equal(refreshed.Body, admin.Body) {
			t.Fatal("expiry kept stale wait hint")
		}
		r.window = nil
	}
}
