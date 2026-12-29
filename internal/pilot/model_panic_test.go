package pilot

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

const adapterPrivate = "synthetic-private-model-response"

type interruptedAdapter struct {
	*recorder
	before func(context.Context, string) (agent.Usage, error)
}

func (m *interruptedAdapter) Propose(ctx context.Context, req agent.Task) (agent.Proposal, error) {
	if usage, err := m.before(ctx, "code"); err != nil {
		return agent.Proposal{Usage: usage}, err
	}
	return m.recorder.Propose(ctx, req)
}

func (m *interruptedAdapter) Plan(ctx context.Context, req agent.Task) (agent.Plan, error) {
	usage, err := m.before(ctx, "plan")
	return agent.Plan{Usage: usage}, err
}

func (m *interruptedAdapter) Review(ctx context.Context, req agent.Task, p agent.Proposal) (agent.Review, error) {
	if usage, err := m.before(ctx, "review"); err != nil {
		return agent.Review{Usage: usage}, err
	}
	return m.recorder.Review(ctx, req, p)
}

func TestModelPanicStopsUntilExplicitRetry(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"backup"}}}}`)
	var calls int
	e.models = &interruptedAdapter{f, func(context.Context, string) (agent.Usage, error) {
		calls++
		panic(adapterPrivate)
	}}
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || calls != 1 || job.Status != "failed" || !job.interruptedCall() ||
		len(job.Calls) != 1 || job.Attempt != 1 || len(f.publications) > 0 || e.step(t.Context()) {
		t.Fatal("panic was retried or authorized publication")
	}
	if e.fault != nil || len(e.active) != 0 || len(e.allowance.seats) != 0 || len(e.allowance.claims) != 0 ||
		len(e.db.Inflight) != 0 || e.reserved != 0 || job.reservation != 0 {
		t.Fatal("did not release worker, registration or reservation")
	}
	want := e.cfg.route(false).writer.callEstimate()
	h := attemptList(t, e, job.ID, 1)[0]
	rec := job.Calls[0]
	if !h.Estimated || h.Calls != 1 || h.Status != "interrupted" || rec.Status != "failed" || !rec.Estimated ||
		rec.Fallback || rec.Usage != (agent.Usage{}) || !strings.Contains(job.Error, "手动重试") {
		t.Fatal("uncertain charge was not identified")
	}
	checkCallSpend(t, want, h.Cost, rec.Cost, job.Cost, e.db.Spent, e.db.RepoSpend[job.Repo], e.db.RoleSpend["main"])
	raw := callSnapshot(t, e)
	if bytes.Contains(raw, []byte(adapterPrivate)) {
		t.Fatal("private panic value persisted")
	}
	x, xf := bootCallSnapshot(t, e, raw)
	if x.step(t.Context()) || x.db.Spent != want || len(x.db.Tasks[0].Calls) != 1 {
		t.Fatal("restart reissued or charged a second request")
	}
	if err := x.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	if !x.step(t.Context()) || len(xf.requested) != 1 || xf.requested[0].Feedback != "" ||
		len(xf.publications) != 1 || x.db.Tasks[0].Status != "pr_open" {
		t.Fatal("manual retry did not perform a fresh attempt")
	}
}

func TestModelPanicDuringFallbackKeepsOriginalPR(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"repair":{"enabled":true,"model":"repair","fallback":{"model":"backup","input_per_million_usd":2}}}}`)
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "pr_open" {
		t.Fatal("first publication failed")
	}
	before, previous := job.Cost, *job
	f.status = forge.Status{State: "changes_requested", Feedback: "please handle y", HeadSHA: job.Head}
	if err := e.SyncPRs(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	job.Next = time.Time{}
	n := 0
	e.models = &interruptedAdapter{f, func(context.Context, string) (agent.Usage, error) {
		n++
		if n == 1 {
			return agent.Usage{Input: 100}, context.DeadlineExceeded
		}
		panic(adapterPrivate)
	}}
	if !e.step(t.Context()) || n != 2 || job.Status != "failed" || len(job.Calls) != 4 ||
		job.Calls[2].Estimated || !job.Calls[3].Fallback || !job.Calls[3].Estimated ||
		job.Head != previous.Head || job.Number != previous.Number || job.Branch != previous.Branch ||
		len(f.publications) != 1 || job.PR != previous.PR {
		t.Fatal("lost PR or fallback settlement")
	}
	want := e.cfg.route(true).writer.fallback().callEstimate() + .0001
	checkCallSpend(t, want, e.db.RoleSpend["repair"], job.Cost-before, e.db.Spent-before)
	e.models = f
	if err := e.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) || len(f.publications) != 2 || job.Status != "pr_open" ||
		f.publications[1].ExpectedPR != previous.Number || f.publications[1].ExpectedHead != previous.Head ||
		!strings.Contains(f.requested[1].Feedback, "please handle y") || strings.Contains(f.requested[1].Feedback, "估算") {
		t.Fatal("manual retry lost prior review feedback or updated a different PR")
	}
}

func TestModelPanicParallelReviewPreservesOtherTask(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[{"name":"QA","stage":"review","parallel":true,"enabled":true}]}}`)
	if err := e.Create("demo/checkout", "another", ""); err != nil {
		t.Fatal(err)
	}
	ctx, other := callJob(t, e)
	var reviews atomic.Int32
	e.models = &interruptedAdapter{f, func(ctx context.Context, stage string) (agent.Usage, error) {
		if stage == "review" && reviews.Add(1) == 1 {
			panic(adapterPrivate)
		}
		return agent.Usage{}, nil
	}}
	err := e.invoke(ctx, other, other.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		if !e.step(t.Context()) || reviews.Load() != 2 || len(e.db.Inflight) != 1 || e.db.Inflight[0].TaskID != other.ID ||
			len(f.publications) != 0 || len(e.db.Pending) != 0 || len(e.active) != 1 {
			t.Fatal("one panic corrupted another active task or sibling")
		}
		raw := callSnapshot(t, e)
		var failed *Task
		for _, job := range e.db.Tasks {
			if job.ID != other.ID {
				failed = job
			}
		}
		if failed == nil || failed.Status != "failed" || !failed.interruptedCall() || len(failed.Calls) != 3 ||
			failed.Calls[1].Estimated || failed.Calls[1].Status != "ok" || !failed.Calls[2].Estimated ||
			failed.ApprovalID != "" || bytes.Contains(raw, []byte(adapterPrivate)) {
			t.Fatal("invalid wave settlement")
		}
		want := e.cfg.route(false).after[0].callEstimate() + .00015
		checkCallSpend(t, want, failed.Cost, e.db.Spent, attemptList(t, e, failed.ID, 1)[0].Cost)
		return agent.Usage{Input: 200}, nil
	})
	if err != nil || len(e.db.Inflight) != 0 || e.find(other.ID).Cost != .0002 {
		t.Fatal("other settlement lost", err)
	}
}

func TestModelPanicAndCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "cancel-paid", "cancel-panic", "shutdown", "shutdown-panic", "timeout", "timeout-panic", "nil-panic"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"planner":{"enabled":true,"fallback":{"model":"backup"}}}}`)
			job := e.db.Tasks[0]
			parent, stop := context.WithCancel(t.Context())
			defer stop()
			calls := 0
			e.models = &interruptedAdapter{f, func(ctx context.Context, stage string) (agent.Usage, error) {
				calls++
				switch {
				case mode == "nil-panic":
					panic(nil)
				case strings.HasPrefix(mode, "cancel"):
					if err := e.Action(job.ID, "cancel"); err != nil {
						t.Fatal(err)
					}
				case strings.HasPrefix(mode, "shutdown"):
					stop()
				case strings.HasPrefix(mode, "timeout"):
					if mode == "timeout-panic" {
						panic(context.DeadlineExceeded)
					}
					return agent.Usage{}, context.DeadlineExceeded
				}
				if strings.HasSuffix(mode, "-panic") {
					panic(adapterPrivate)
				}
				if mode == "cancel-paid" {
					return agent.Usage{Input: 100}, ctx.Err()
				}
				return agent.Usage{}, ctx.Err()
			}}
			if !e.step(parent) || len(e.db.Inflight) != 0 || len(f.publications) > 0 || e.reserved != 0 {
				t.Fatal("unexpected settlement")
			}
			wantStatus, wantCalls, wantCost := "cancelled", 1, 0.
			panicked := strings.HasSuffix(mode, "-panic")
			if panicked {
				wantCost = e.cfg.route(false).before[0].callEstimate()
				if mode != "cancel-panic" {
					wantStatus = "failed"
				}
			} else if mode == "cancel-paid" {
				wantCost = .0001
			} else if mode == "shutdown" {
				wantStatus = "queued"
			} else if mode == "timeout" {
				wantStatus, wantCalls = "queued", 2
			}
			if calls != wantCalls || len(job.Calls) != wantCalls || job.Status != wantStatus ||
				job.Calls[0].Estimated != panicked || (mode == "shutdown") != (job.Attempt == 0) {
				t.Fatal("ordinary cancellation or timeout treated as a panic", job.Status, calls, job.Attempt)
			}
			checkCallSpend(t, wantCost, e.db.Spent, job.Cost, e.db.RepoSpend[job.Repo], e.db.RoleSpend["planner"])
			callSnapshot(t, e)
		})
	}
}

func TestModelPanicSettlementStorageFault(t *testing.T) {
	e, f := liveHarness(t)
	path, bad := e.path, filepath.Join(t.TempDir(), "missing", "live.json")
	e.models = &interruptedAdapter{f, func(context.Context, string) (agent.Usage, error) {
		e.path = bad
		panic(adapterPrivate)
	}}
	if !e.step(t.Context()) || e.fault == nil || !e.db.Paused || e.step(t.Context()) {
		t.Fatal("storage failure swallowed")
	}
	e.path = path
	raw := callSnapshot(t, e)
	if len(readCallState(t, raw).Inflight) != 1 {
		t.Fatal("lost durable registration")
	}
	x, _ := bootCallSnapshot(t, e, raw)
	if x.step(t.Context()) || x.db.Tasks[0].Status != "failed" || len(x.db.Tasks[0].Calls) != 1 {
		t.Fatal("failed settlement was retried")
	}
	checkCallSpend(t, e.cfg.route(false).writer.callEstimate(), e.db.Spent, x.db.Spent)
}

func TestModelPanicGuardDoesNotHideWorkerBugs(t *testing.T) {
	e, _ := liveHarness(t)
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		panic("unrelated worker failure")
	}
	defer func() {
		if recover() != "unrelated worker failure" {
			t.Fatal("intercepted a panic outside the model callback")
		}
	}()
	e.step(t.Context())
}
