package pilot

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestInterruptedRejectedReview(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[
		{"name":"QA","stage":"review","enabled":true,"parallel":true},
		{"name":"API","stage":"review","enabled":true,"parallel":true},
		{"name":"UX","stage":"review","enabled":true,"parallel":true}]}}`)
	f.reject = true
	e.models = changingRefusal{f, strings.Repeat("R", 4096)}
	ctx, job := callJob(t, e)
	// Capture exactly the durable bytes between the last reviewer settling
	// and the worker saving the (in this case oversized) combined feedback.
	var res result
	if err := e.execute(ctx, job, &res); err == nil || len(err.Error()) <= agent.MaxFeedbackBytes {
		t.Fatal("missing rejection wave")
	}
	raw := callSnapshot(t, e)
	original := readCallState(t, raw)
	before := original.Tasks[0]
	if before.Status != "reviewing" || before.Feedback != "" || len(original.Inflight) != 0 ||
		len(before.Calls) != 5 || !bool(before.Calls[4].ReviewRejected) || before.Cost <= 0 {
		t.Fatal("wrong interruption point")
	}
	for range 2 {
		x, r := bootCallSnapshot(t, e, raw)
		got := x.find(job.ID)
		h := x.db.History[job.ID][0]
		if got.Status != "failed" || !strings.Contains(got.Error, "审查") || !strings.Contains(got.Error, "手动重试") ||
			got.Attempt != before.Attempt || h.Status != "interrupted" || !strings.Contains(h.Failure, "审查要求修改") ||
			h.Calls != len(before.Calls) || h.Cost != before.Cost ||
			!slices.Equal(got.Calls, before.Calls) || got.Cost != before.Cost || x.db.Spent != original.Spent ||
			!maps.Equal(x.db.RoleSpend, original.RoleSpend) || !maps.Equal(x.db.RepoSpend, original.RepoSpend) ||
			len(x.db.Pending) != 0 || x.step(t.Context()) || len(r.requested) != 0 || len(r.publications) != 0 {
			t.Fatal("lost rejection or repeated a settled call", got.Status, len(got.Calls))
		}
		raw = callSnapshot(t, x)
	}
	x, r := bootCallSnapshot(t, e, raw)
	if err := x.Action(job.ID, "retry"); err != nil || !x.step(t.Context()) || len(r.requested) != 1 || len(r.publications) != 1 {
		t.Fatal("explicit retry did not perform a fresh review", err)
	}
	if err := e.Action(job.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	x, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.find(job.ID).Status != "cancelled" || x.step(t.Context()) {
		t.Fatal("startup replaced operator cancellation")
	}
}

func TestInterruptedReviewOnlyUsesCurrentCalls(t *testing.T) {
	e, f := liveHarness(t)
	f.reject = true
	repeatStep(t, e, e.db.Tasks[0], "queued", 1)
	raw := callSnapshot(t, e)
	x, _ := bootCallSnapshot(t, e, raw)
	if x.db.Tasks[0].Status != "queued" || x.db.Tasks[0].Feedback == "" {
		t.Fatal("a completed rejection was mistaken for an interruption")
	}
	for _, kind := range []string{"prior", "zero", "outside", "approved"} {
		t.Run(kind, func(t *testing.T) {
			db := readCallState(t, raw)
			job := db.Tasks[0]
			job.Status = "reviewing"
			a := &db.History[job.ID][0]
			a.Status, a.Finished = "reviewing", time.Time{}
			switch kind {
			case "prior":
				job.Attempt++
				a.Attempt = job.Attempt
			case "zero":
				// An unpaid interruption can reuse an attempt number.
				a.Calls, a.Cost = 0, 0
			case "outside":
				job.Calls[0], job.Calls[1] = job.Calls[1], job.Calls[0]
				a.Calls, a.Cost = 1, job.Calls[1].Cost
			case "approved":
				job.Calls[1].ReviewRejected = false
			}
			y, _ := bootCallSnapshot(t, e, encodeCallState(t, db))
			if y.find(job.ID).Status != "queued" {
				t.Fatal("old or absent refusal stopped recovery")
			}
		})
	}
}

func TestInterruptedReviewPendingCallsSettleFirst(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[{"name":"QA","enabled":true,"stage":"review","parallel":true}]}}`)
	ctx, job := callJob(t, e)
	roles := job.dispatch.route(false).after
	if err := e.stage(ctx, job.ID, "reviewing", "review", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.invoke(ctx, job, roles[0], func(Models) (agent.Usage, error) {
		return agent.Usage{Output: 50}, &reviewRefusal{role: roles[0].name, feedback: "revise"}
	}); err == nil {
		t.Fatal("expected explicit refusal")
	}
	var raw []byte
	if err := e.invoke(ctx, job, roles[1], func(Models) (agent.Usage, error) {
		raw = callSnapshot(t, e)
		return agent.Usage{Output: 50}, nil
	}); err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, raw)
	got := x.find(job.ID)
	if !got.interruptedCall() || got.Status != "failed" || len(got.Calls) != 2 || !bool(got.Calls[0].ReviewRejected) ||
		!got.Calls[1].Estimated || len(x.db.Inflight) != 0 || x.step(t.Context()) {
		t.Fatal("unsettled sibling did not retain the billing stop")
	}
	checkCallSpend(t, got.Calls[0].Cost+roles[1].callEstimate(), got.Cost, x.db.Spent)
}
