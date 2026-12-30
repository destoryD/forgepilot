package pilot

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Cancel the scheduler and its real child after execute returns, exactly
// when work releases the worker. No sleeps or independent worker contexts.
func stopAtSettlement(t *testing.T, e *Engine) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub, job, ok := e.claim(ctx)
	if !ok {
		t.Fatal("no dispatch")
	}
	stop := e.active[job.ID]
	e.active[job.ID] = func() {
		cancel()
		stop()
	}
	e.work(ctx, sub, job)
	if ctx.Err() == nil || sub.Err() == nil || e.reserved != 0 || len(e.db.Inflight) != 0 || len(e.active) != 0 {
		t.Fatal("worker did not stop cleanly")
	}
}

func TestShutdownAfterReviewOutage(t *testing.T) {
	e, repo, m := startReview(t, reviewPolicy)
	stopAtSettlement(t, e)
	job := e.db.Tasks[0]
	if job.Status != "failed" || job.Attempt != 1 || job.Max <= 1 || !e.db.ReviewCandidates[job.ID].matches(job) ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "fallback"}) || len(repo.publications) != 0 ||
		len(e.db.Pending) != 0 || job.Cost <= 0 || job.Cost != e.db.Spent || attemptList(t, e, job.ID, 1)[0].Status != "failed" {
		t.Fatalf("finished review was lost: status=%s candidates=%d calls=%v", job.Status, len(e.db.ReviewCandidates), m.calls)
	}
	x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.step(t.Context()) || len(f.requested) != 0 || x.db.Spent != job.Cost || reviewQuote(t, x).Queued {
		t.Fatal("restart bypassed explicit re-review confirmation")
	}
}

func TestShutdownAfterRepeatedFailure(t *testing.T) {
	for _, stage := range []string{"test", "review"} {
		t.Run(stage, func(t *testing.T) {
			e, f := liveHarness(t)
			f.reject = true
			message := "check y"
			if stage == "test" {
				message = "failed assertion"
				e.test = func(context.Context, string, []string, map[string]string) (string, error) {
					return message, agent.ErrTestFailed
				}
			}
			job := e.db.Tasks[0]
			repeatStep(t, e, job, "queued", 1)
			job.Next = time.Time{}
			stopAtSettlement(t, e)
			if job.Status != "failed" || job.Attempt != 2 || job.Max <= 2 || !strings.Contains(job.Error, "连续 2 次") ||
				!strings.Contains(job.Error, message) || len(f.requested) != 2 || len(f.publications) != 0 || job.Cost != e.db.Spent {
				t.Fatalf("repeat stop lost: status=%s count=%d error=%q", job.Status, job.Repetition.Count, job.Error)
			}
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			h := attemptList(t, x, job.ID, 2)[0]
			if x.step(t.Context()) || h.Status != "failed" || !strings.Contains(h.Failure, "已停止自动重试") || strings.Contains(h.Failure, message) {
				t.Fatal("restart lost the stop or leaked the original failure into history", h.Failure)
			}
		})
	}
}

func TestShutdownAfterDifferentFailure(t *testing.T) {
	for _, mode := range []string{"patch", "stage", "mixed", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			f.reject = true
			job := e.db.Tasks[0]
			repeatStep(t, e, job, "queued", 1)
			prior := job.Repetition
			job.Next = time.Time{}
			want := 0
			switch mode {
			case "patch":
				want = 1
				e.models = alternateWriter{f, "src/y", "different"}
				e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
			case "stage":
				want = 1
				e.test = func(context.Context, string, []string, map[string]string) (string, error) {
					return "new test error", agent.ErrTestFailed
				}
			case "mixed":
				applyPolicy(t, e, `{"workflow":{"pause_review_failure":true},"agents":{"specialists":[{"name":"Extra","stage":"review","parallel":true,"enabled":true}]}}`)
				e.models = &partialRefusal{recorder: f}
			case "disabled":
				applyPolicy(t, e, `{"workflow":{"repeat_failure_limit":0}}`)
			}
			stopAtSettlement(t, e)
			if job.Status != "queued" || job.Attempt != 2 || job.Repetition.Count != want || job.Repetition == prior ||
				len(e.db.ReviewCandidates) != 0 || len(f.publications) != 0 || attemptList(t, e, job.ID, 2)[0].Status != "retry" {
				t.Fatal("unrelated or disabled failure treated as a repeat", job.Status, job.Repetition)
			}
			if mode == "stage" && !strings.Contains(job.Feedback, "new test error") {
				t.Fatal("lost current repair feedback")
			}
			callSnapshot(t, e)
		})
	}
}

func TestShutdownDuringReview(t *testing.T) {
	for _, mode := range []string{"shutdown", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			e, repo, m := startReview(t, reviewPolicy)
			job := e.db.Tasks[0]
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := e.models.(*agent.Client)
			client.HTTPClient.Transport = settingsTransport(func(r *http.Request) (*http.Response, error) {
				resp, err := m.RoundTrip(r)
				if m.calls[len(m.calls)-1] == "review" {
					if mode == "cancel" {
						if err := e.Action(job.ID, "cancel"); err != nil {
							t.Fatal(err)
						}
					}
					cancel() // the review response has not reached the caller
				}
				return resp, err
			})
			if !e.step(ctx) || len(e.db.ReviewCandidates) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 ||
				!slices.Equal(m.calls, []string{"plan", "code", "review"}) || job.Attempt != 1 || job.Cost <= 0 || job.Cost != e.db.Spent {
				t.Fatal("interrupted review was retained, retried or not settled", job.Status, m.calls)
			}
			status, attempt := "queued", "interrupted"
			if mode == "cancel" {
				status, attempt = "cancelled", "cancelled"
			}
			if job.Status != status || attemptList(t, e, job.ID, 1)[0].Status != attempt {
				t.Fatal("lost cancellation", job.Status)
			}
			callSnapshot(t, e)
		})
	}
}

type stopAfterVerdict struct {
	*recorder
	cancel context.CancelFunc
	outage bool
}

// Formatting the adapter error happens after the reviewer has classified
// the outage, but before the call has been charged.
type stopOnWrap struct{ context.CancelFunc }

func (s stopOnWrap) Error() string { s.CancelFunc(); return "reviewer timed out" }
func (stopOnWrap) Unwrap() error   { return context.DeadlineExceeded }

func (m stopAfterVerdict) Review(ctx context.Context, task agent.Task, p agent.Proposal) (agent.Review, error) {
	if m.outage {
		return agent.Review{}, stopOnWrap{m.cancel}
	}
	result, err := m.recorder.Review(ctx, task, p)
	m.cancel()
	return result, err
}

func TestShutdownBeforeReviewSettlement(t *testing.T) {
	for _, kind := range []string{"refusal", "outage"} {
		t.Run(kind, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"workflow":{"pause_review_failure":true}}`)
			e.forge = &reviewRepo{f, reviewBase, "old"}
			f.reject = true
			job := e.db.Tasks[0]
			outage := kind == "outage"
			if !outage {
				repeatStep(t, e, job, "queued", 1)
				job.Next = time.Time{}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.models = stopAfterVerdict{f, cancel, outage}
			if !e.step(ctx) || ctx.Err() == nil || len(job.Calls) != 2*job.Attempt {
				t.Fatal("did not settle the review at shutdown")
			}
			call := job.Calls[len(job.Calls)-1]
			_, held := e.db.ReviewCandidates[job.ID]
			if job.Status != "failed" || held != outage || bool(call.ReviewRejected) == outage || !outage && !strings.Contains(job.Error, "连续 2 次") ||
				job.Cost != e.db.Spent || len(f.publications) != 0 || len(e.db.Inflight) != 0 || e.reserved != 0 {
				t.Fatalf("status=%s held=%v refusal=%v error=%s", job.Status, held, call.ReviewRejected, job.Error)
			}
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.step(t.Context()) {
				t.Fatal("restart dispatched a paid retry")
			}
		})
	}
}

func TestShutdownBeforeTestSettlement(t *testing.T) {
	for _, mode := range []string{"failure", "cancel", "deadline", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			job := e.db.Tasks[0]
			e.test = func(context.Context, string, []string, map[string]string) (string, error) {
				return "failed", agent.ErrTestFailed
			}
			repeatStep(t, e, job, "queued", 1)
			job.Next = time.Time{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.test = func(context.Context, string, []string, map[string]string) (string, error) {
				err := agent.ErrTestFailed
				switch mode {
				case "cancel":
					if err := e.Action(job.ID, "cancel"); err != nil {
						t.Fatal(err)
					}
				case "deadline":
					err = errors.Join(err, context.DeadlineExceeded)
				case "interrupted":
					err = errors.Join(err, context.Canceled)
				}
				cancel()
				return "assertion failed", err
			}
			if !e.step(ctx) || len(f.requested) != 2 || len(job.Calls) != 2 || job.Cost != e.db.Spent || len(f.publications) != 0 {
				t.Fatal("wrong charge or publication")
			}
			switch mode {
			case "failure":
				if job.Status != "failed" || !strings.Contains(job.Error, "连续 2 次") || !strings.Contains(job.Error, "assertion failed") {
					t.Fatal("completed failure lost", job.Status, job.Error)
				}
			case "cancel":
				if job.Status != "cancelled" {
					t.Fatal("manual cancellation lost")
				}
			default:
				if job.Status != "queued" || attemptList(t, e, job.ID, 2)[0].Status != "interrupted" {
					t.Fatal("interrupted test counted", job.Status)
				}
			}
			callSnapshot(t, e)
		})
	}
}

func TestShutdownAfterTighterPatchLimit(t *testing.T) {
	e, f := liveHarness(t)
	e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","max_files":1}]}`)
		return "", nil
	}
	stopAtSettlement(t, e)
	job := e.db.Tasks[0]
	if job.Status != "failed" || !strings.Contains(job.Error, "补丁限制已收紧") || job.Attempt != 1 ||
		len(job.Calls) != 2 || job.Cost != e.db.Spent || len(e.db.Pending) != 0 || len(f.publications) != 0 {
		t.Fatal("lost permanent policy stop", job.Status, job.Error)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.step(t.Context()) {
		t.Fatal("policy violation triggered a second paid attempt")
	}
}
