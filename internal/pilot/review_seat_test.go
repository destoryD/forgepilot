package pilot

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// Occupy a real seat until settlement, without relying on scheduler order
// or a slow provider. The blocked role never registers a paid request.
func runWithOccupiedSeat(t *testing.T, e *Engine, model string) {
	t.Helper()
	wait := e.modelSeatWait
	e.modelSeatWait = 75 * time.Millisecond
	defer func() { e.modelSeatWait = wait }()
	sub, job := callJob(t, e)
	for _, r := range job.dispatch.chargeableRoles(&job) {
		if r.profile.Model != model {
			if r.profile.Fallback == nil || r.profile.Fallback.Model != model {
				continue
			}
			r = r.fallback()
		}
		release, err := e.acquireModel(sub, job, r)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		e.work(t.Context(), sub, job)
		return
	}
	t.Fatal("missing model", model)
}

const seatReviewPolicy = `{"model_concurrency":1,"agents":{
 "planner":{"enabled":true,"model":"plan"},"main":{"model":"code"},
 "reviewer":{"model":"review","fallback":{"model":"fallback"}},
 "specialists":[
  {"enabled":true,"stage":"review","name":"QA","model":"QA","when":"first","parallel":true},
  {"enabled":true,"stage":"review","name":"Final","model":"second","when":"first","parallel":true,"depends_on":["QA"]}
 ]}}`

func TestReviewSeatTimeoutPreservesFirstReview(t *testing.T) {
	e, repo, m := startReview(t, seatReviewPolicy)
	m.unavailable = false
	task := e.db.Tasks[0]
	maxAttempts := task.Max
	runWithOccupiedSeat(t, e, "QA")
	if task.Status != "failed" || task.Feedback != "" || task.Attempt != 1 || task.Max != maxAttempts || task.Max <= 1 ||
		!strings.Contains(task.Error, "并发名额超时") || !strings.Contains(task.Error, "已保留") || e.step(t.Context()) ||
		!slices.Equal(m.calls, []string{"plan", "code", "review"}) || m.tests != 1 || len(repo.publications) != 0 ||
		len(e.db.Inflight) != 0 || len(e.db.Pending) != 0 || len(task.Calls) != 3 || reviewQuote(t, e).SourceAttempt != 1 {
		t.Fatal("unexpected automatic repair or incomplete receipt", task.Status, task.Error, m.calls)
	}
	checkCallSpend(t, .0003, task.Cost, e.db.Spent)
	checkCallSpend(t, 0, e.reserved)
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models, x.forge = e.models, repo
	task = x.db.Tasks[0]
	if x.step(t.Context()) || task.Status != "failed" {
		t.Fatal("restart dispatched without consent")
	}
	enqueueReview(t, x)
	plan := readDispatchPlan(t, requireQueueDetail(t, x, task, "ready"))
	if !plan.ReviewOnly || plan.Repair || plan.Approval != "required" || len(plan.Waves) != 2 ||
		len(plan.Waves[0].Roles) != 2 || plan.Waves[1].Roles[0].Name != "Final" {
		t.Fatal("lost dependent reviewer", plan)
	}
	if !x.step(t.Context()) || task.Status != "awaiting_approval" || task.Attempt != 2 || task.ApprovalID == "" ||
		len(repo.publications) != 0 || m.tests != 2 || len(m.calls) != 6 || m.calls[5] != "second" ||
		!slices.Contains(m.calls[3:5], "QA") || !slices.Contains(m.calls[3:5], "review") ||
		x.db.Pending[task.ID].Changes["src/y"] != "new" {
		t.Fatal("incomplete review or extra coding", task.Status, m.calls)
	}
	checkCallSpend(t, .0006, task.Cost, x.db.Spent)
	callSnapshot(t, x)
}

func TestReviewSeatTimeoutRequiresNewConsent(t *testing.T) {
	e, _, m := failedReview(t)
	// This limit is per role. The global model limit remains disabled.
	applyPolicy(t, e, strings.Replace(reviewPolicy, `"reviewer":{`, `"reviewer":{"max_concurrency":1,`, 1))
	task := e.db.Tasks[0]
	old := reviewQuote(t, e).Revision
	enqueueReview(t, e)
	m.unavailable = false
	runWithOccupiedSeat(t, e, "review")
	if task.Status != "failed" || task.Attempt != 2 || task.Feedback != "" || m.tests != 2 || len(m.calls) != 4 ||
		reviewQuote(t, e).SourceAttempt != 2 || e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{old, true}) == nil || e.step(t.Context()) {
		t.Fatal("renewed an expired grant", task.Status, task.Error, m.calls)
	}
	enqueueReview(t, e)
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || m.tests != 3 || !slices.Equal(m.calls[4:], []string{"review", "QA"}) {
		t.Fatal("review after second confirmation", task.Status, m.calls)
	}
	callSnapshot(t, e)
}

func TestReviewSeatTimeoutDuringRepairFallback(t *testing.T) {
	e, _, m := startReview(t, strings.Replace(reviewPolicy, `"workflow":`, `"model_concurrency":1,"workflow":`, 1))
	task := e.db.Tasks[0]
	task.Feedback = "preserve original repair instructions"
	runWithOccupiedSeat(t, e, "fallback")
	if task.Status != "failed" || task.Feedback != "preserve original repair instructions" ||
		!strings.Contains(task.Error, "并发名额超时") || !slices.Equal(m.calls, []string{"plan", "code", "review"}) {
		t.Fatal("unexpected fallback request or lost repair instructions", task.Status, task.Error, m.calls)
	}
	m.unavailable = false
	enqueueReview(t, e)
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || m.tests != 2 ||
		!slices.Equal(m.calls[3:], []string{"review", "second"}) {
		t.Fatal("lost repair phase", task.Status, m.calls)
	}
	callSnapshot(t, e)
}

func TestReviewSeatTimeoutSafety(t *testing.T) {
	for _, mode := range []string{"unavailable", "refusal", "unauthorized", "invalid-base", "writer", "existing-pr"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "existing-pr" {
				e, f, task := queuedCorrection(t)
				applyPolicy(t, e, `{"model_concurrency":1,"agents":{"reviewer":{"model":"review"}}}`)
				runWithOccupiedSeat(t, e, "review")
				if task.Status != "failed" || !strings.Contains(task.Error, "并发名额超时") || task.Number == 0 ||
					len(e.db.ReviewCandidates) != 0 || len(f.publications) != 1 || e.step(t.Context()) {
					t.Fatal("existing PR retried", task.Status, task.Error)
				}
				callSnapshot(t, e)
				return
			}
			e, repo, m := startReview(t, seatReviewPolicy)
			task := e.db.Tasks[0]
			m.unavailable = mode == "unavailable"
			m.bad = mode
			model, status := "QA", "failed"
			switch mode {
			case "refusal", "unauthorized":
				model = "review"
				if mode == "refusal" {
					status = "queued"
				}
			case "writer":
				model, status = "code", "queued"
			case "invalid-base":
				repo.sha = strings.Repeat("0", 40)
			}
			runWithOccupiedSeat(t, e, model)
			if task.Status != status || len(repo.publications) != 0 || len(e.db.Pending) != 0 ||
				(len(e.db.ReviewCandidates) != 0) != (mode == "unavailable") ||
				mode == "refusal" && !strings.Contains(task.Feedback, "logic bug") ||
				mode == "invalid-base" && !strings.Contains(task.Error, "未能保留") ||
				mode == "writer" && (m.tests != 0 || len(m.calls) != 1) {
				t.Fatal(task.Status, task.Error, task.Feedback, m.calls)
			}
			callSnapshot(t, e)
		})
	}
	if temporaryReviewFailure(errors.New(errModelSeatTimeout.Error())) {
		t.Fatal("untyped provider text accepted as a seat timeout")
	}
}
