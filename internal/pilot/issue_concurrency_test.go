package pilot

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// The remote Issue and its timing are independent of the scanner's recorder.
// No network, sleeps inside the mock, or assumptions about which role wins.
type interleavedIssue struct {
	*recorder
	checks, plans, reviews atomic.Int32
	observe                func(context.Context, int) error
}

func (f *interleavedIssue) CheckIssue(ctx context.Context, repo, label string, number int) (forge.Issue, error) {
	if repo != "demo/checkout" || label != "forgepilot" || number != 9 {
		return forge.Issue{}, errors.New("unexpected issue target")
	}
	n := int(f.checks.Add(1))
	if f.observe != nil {
		if err := f.observe(ctx, n); err != nil {
			return forge.Issue{}, err
		}
	}
	return forge.Issue{Number: 9, Title: "fix y", Body: "expected behavior"}, nil
}

func (f *interleavedIssue) Plan(context.Context, agent.Task) (agent.Plan, error) {
	f.plans.Add(1)
	return agent.Plan{Advice: "plan", Usage: agent.Usage{Input: 10}}, nil
}

func (f *interleavedIssue) Review(ctx context.Context, task agent.Task, p agent.Proposal) (agent.Review, error) {
	f.reviews.Add(1)
	return f.recorder.Review(ctx, task, p)
}

func issueWorker(t *testing.T, e *Engine, sub context.Context, job Task) func() {
	t.Helper()
	done := make(chan struct{})
	cancel := e.active[job.ID]
	parent := t.Context()
	go func() {
		defer close(done)
		e.work(parent, sub, job)
	}()
	wait := func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Issue worker did not finish")
		}
	}
	t.Cleanup(func() { cancel(); wait() })
	return wait
}

// Wait for a specific engine transition, not a scheduler-dependent delay.
func awaitIssueState(t *testing.T, e *Engine, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.mu.Lock()
		ok := ready()
		e.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("expected Issue guard transition never happened")
		}
		time.Sleep(time.Millisecond)
	}
}

func checkIssueStopped(t *testing.T, e *Engine, f *interleavedIssue, status string, calls int) {
	t.Helper()
	job := e.db.Tasks[0]
	if job.Status != status || len(job.Calls) != calls || len(f.publications) != 0 ||
		len(e.db.Pending) != 0 || len(e.db.Proofs) != 0 || job.JournalDigest != "" || job.ApprovalID != "" ||
		len(e.db.Inflight) != 0 || len(e.active) != 0 || len(e.allowance.seats) != 0 || len(e.allowance.claims) != 0 || e.reserved != 0 {
		t.Fatalf("work continued or leaked a reservation: status %s calls %d", job.Status, len(job.Calls))
	}
	if f.plans.Load() != 0 || len(f.requested) != min(calls, 1) || int(f.reviews.Load()) != max(0, calls-1) ||
		(job.Cost > 0) != (calls > 0) || job.Cost != e.db.Spent || e.step(t.Context()) {
		t.Fatal("incorrect billing or automatic retry")
	}
	saved := readCallState(t, callSnapshot(t, e))
	if len(saved.Inflight) > 0 || saved.Tasks[0].Status != status || saved.Tasks[0].Cost != job.Cost || len(saved.Tasks[0].Calls) != calls {
		t.Fatal("durable outcome differs from completed work")
	}
}

func TestIssueConcurrencySeatWait(t *testing.T) {
	e, r := liveHarness(t)
	applyPolicy(t, e, `{"model_concurrency":1}`)
	var withdrawn atomic.Bool
	f := &interleavedIssue{recorder: r, observe: func(context.Context, int) error {
		if withdrawn.Load() {
			return forge.ErrIssueChanged
		}
		return nil
	}}
	e.forge, e.models = f, f
	ctx, job := callJob(t, e)
	release, err := e.acquireModel(ctx, job, job.dispatch.route(false).writer)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	wait := issueWorker(t, e, ctx, job)
	awaitIssueState(t, e, func() bool { return e.allowance.changed != nil })
	withdrawn.Store(true)
	release()
	wait()
	if f.checks.Load() != 1 {
		t.Fatal("expected one check after the seat was available")
	}
	checkIssueStopped(t, e, f, "cancelled", 0)
}

func TestIssueConcurrencyParallelRoles(t *testing.T) {
	for _, stage := range []string{"plan", "review"} {
		for _, seats := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d-seats", stage, seats), func(t *testing.T) {
				e, r := liveHarness(t)
				applyPolicy(t, e, fmt.Sprintf(`{"model_concurrency":%d,"agents":{"planner":{"enabled":%t},"specialists":[{"name":"Parallel","stage":"%s","enabled":true,"parallel":true}]}}`, seats, stage == "plan", stage))
				paid, status := 0, "cancelled"
				if stage == "review" {
					paid, status = 1, "failed"
				} // writer has settled
				gate := make(chan struct{})
				f := &interleavedIssue{recorder: r, observe: func(ctx context.Context, n int) error {
					if n <= paid {
						return nil
					}
					if n == paid+1 {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-gate:
						}
						if seats == 1 {
							return forge.ErrIssueChanged
						}
						return nil // late positive after sibling observed withdrawal
					}
					if seats == 2 && n == paid+2 {
						return forge.ErrIssueChanged
					}
					return nil
				}}
				e.forge, e.models = f, f
				ctx, job := callJob(t, e)
				wait := issueWorker(t, e, ctx, job)
				awaitIssueState(t, e, func() bool {
					if seats == 1 {
						// First checker owns the sole seat while the sibling waits.
						return e.allowance.changed != nil && int(f.checks.Load()) == paid+1
					}
					return job.issueCheck != nil && errors.Is(job.issueCheck.stop, errIssueChanged)
				})
				close(gate)
				wait()
				if int(f.checks.Load()) != paid+seats {
					t.Fatal("lost the negative observation across roles")
				}
				checkIssueStopped(t, e, f, status, paid)
			})
		}
	}
}

func TestIssueConcurrencyDuringCheck(t *testing.T) {
	for _, tc := range []struct {
		name, policy, status string
		paid                 int
	}{
		{"cancel", "", "cancelled", 0},
		{"change-label", `{"issue_label":"other"}`, "failed", 0},
		{"disable-before-review", `{"scanners":["ci"]}`, "failed", 1},
		{"change-after-review", `{"issue_label":"other"}`, "failed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, r := liveHarness(t)
			applyPolicy(t, e, `{"require_approval":true}`)
			entered, release := make(chan struct{}), make(chan struct{})
			f := &interleavedIssue{recorder: r, observe: func(ctx context.Context, n int) error {
				if n == tc.paid+1 {
					close(entered)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-release:
					}
				}
				return nil
			}}
			e.forge, e.models = f, f
			ctx, job := callJob(t, e)
			wait := issueWorker(t, e, ctx, job)
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("missing Issue check")
			}
			if tc.policy == "" {
				if err := e.Action(job.ID, "cancel"); err != nil {
					t.Fatal(err)
				}
			} else {
				applyPolicy(t, e, tc.policy)
			}
			close(release)
			wait()
			checkIssueStopped(t, e, f, tc.status, tc.paid)
		})
	}
}

func TestIssueConcurrencyApprovedReplay(t *testing.T) {
	e, r := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	f := &interleavedIssue{recorder: r}
	e.forge, e.models = f, f
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(job.Calls) != 2 || job.Cost <= 0 {
		t.Fatal("expected a reviewed proposal")
	}
	if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	checks, cost, checksum := f.checks.Load(), job.Cost, job.JournalDigest
	if checks != 3 || checksum == "" || e.db.Proofs[job.ID].Stage != "ready" {
		t.Fatal("missing approved journal")
	}
	// Withdrawal during downtime must prevent even the first remote write.
	// Only a fresh approval may authorize the identical patch again.
	f.observe = func(context.Context, int) error { return forge.ErrIssueChanged }
	e = reopenPublication(t, e, f, f)
	job = e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || job.ApprovalID == "" ||
		job.JournalDigest != checksum || digest(e.db.Pending[job.ID]) != checksum || len(e.db.Proofs) != 0 ||
		f.checks.Load() != checks+1 || job.Cost != cost || len(job.Calls) != 2 || len(f.publications) != 0 ||
		len(f.requested) != 1 || f.reviews.Load() != 1 || e.step(t.Context()) {
		t.Fatal("withdrawn Issue continued on restart")
	}
	if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	f.observe = nil
	checks++
	// This fake loses a response before saving a ref checkpoint. Every
	// remaining ready intent needs its own Issue check without model work.
	for attempt := range 2 {
		f.loseResponse = attempt == 0
		e = reopenPublication(t, e, f, f)
		job = e.db.Tasks[0]
		if job.JournalDigest != checksum || digest(e.db.Pending[job.ID]) != checksum {
			t.Fatal("journal changed on restart")
		}
		job.Next = time.Time{}
		checks++
		if !e.step(t.Context()) || len(f.publications) != attempt+1 || digest(f.publications[attempt]) != checksum ||
			f.checks.Load() != checks || job.Cost != cost || len(job.Calls) != 2 || len(f.requested) != 1 || f.reviews.Load() != 1 {
			t.Fatal("ready replay changed the patch, skipped the Issue check or called a model")
		}
		saved := readCallState(t, callSnapshot(t, e))
		history := saved.History[job.ID]
		last := history[len(history)-1]
		if !last.Replay || last.Calls != 0 || last.Cost != 0 || len(saved.Inflight) != 0 {
			t.Fatal("billed a publication attempt")
		}
	}
	if job.Status != "pr_open" || job.Number != 9 || job.JournalDigest != "" || len(e.db.Pending)+len(e.db.Proofs) != 0 {
		t.Fatal("approved publication not reconciled")
	}
}
