package pilot

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

const autoReviewPolicy = `{"require_approval":true,"workflow":{"pause_review_failure":false},"agents":{
	"planner":{"enabled":true,"model":"plan"},"main":{"model":"code"},
	"reviewer":{"model":"review","fallback":{"model":"fallback"}},
	"specialists":[
		{"enabled":true,"stage":"review","name":"Issue QA","model":"QA","when":"first","sources":["issue"],"parallel":true,"depends_on":["审查"]},
		{"enabled":true,"stage":"review","name":"Repair QA","model":"second","when":"repair","sources":["issue"]},
		{"enabled":true,"stage":"review","name":"Manual QA","model":"manual","sources":["manual"]}
	]}}`

// An automatic retry repeats the whole job. Only a real refusal in the
// failed wave can move it from first-only reviewers to repair-only roles.
func TestReviewRetryPhaseAfterTransientFailure(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		repair, parallel, unavailable bool
		peer                          string
		cost                          float64
	}{
		{"primary-and-fallback-503", false, false, true, "", .0002},
		{"first-only-429", false, false, false, "rate", .0003},
		{"repair-after-refusal", true, false, true, "", .0006},
		{"parallel-outages", false, true, true, "rate", .0002},
		{"parallel-approval", false, true, true, "", .0003},
		{"parallel-refusal", false, true, true, "refusal", .0003},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := autoReviewPolicy
			if tc.parallel {
				policy = strings.Replace(policy, `,"depends_on":["审查"]`, "", 1)
			}
			e, repo, models := startReview(t, policy)
			task := e.db.Tasks[0]
			if tc.repair {
				models.unavailable, models.bad = false, "refusal"
				if !e.step(t.Context()) || task.Status != "queued" || !strings.Contains(task.Feedback, "logic bug") {
					t.Fatal("missing initial refusal", task.Status, task.Feedback)
				}
				task.Next = time.Time{}
			}
			before := task.Feedback
			models.calls = nil
			models.unavailable, models.bad = tc.unavailable, tc.peer
			if !e.step(t.Context()) || task.Status != "queued" || task.Attempt >= task.Max || task.Next.IsZero() ||
				len(e.db.ReviewCandidates) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 {
				t.Fatal("expected a delayed full retry without publication", task.Status, task.Error, models.calls)
			}
			failedWave := []string{"review"}
			if tc.unavailable {
				failedWave = append(failedWave, "fallback")
			}
			if tc.parallel || !tc.unavailable {
				failedWave = append(failedWave, "QA")
			}
			if tc.parallel && len(models.calls) >= 2 {
				slices.Sort(models.calls[2:])
				slices.Sort(failedWave)
			}
			if !slices.Equal(models.calls, append([]string{"plan", "code"}, failedWave...)) {
				t.Fatal("unexpected failed wave", models.calls)
			}
			if tc.peer == "refusal" {
				if !strings.Contains(task.Feedback, "logic bug") {
					t.Fatal("lost parallel veto", task.Feedback)
				}
				before = task.Feedback
			}
			checkCallSpend(t, tc.cost, task.Cost, e.db.Spent, e.db.RepoSpend[task.Repo])
			checkCallSpend(t, 0, e.reserved)
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			x.models, x.forge = e.models, repo
			task = x.find(task.ID)
			task.Next = time.Time{}
			plan := readDispatchPlan(t, requireQueueDetail(t, x, task, "ready"))
			repair := tc.repair || tc.peer == "refusal"
			if plan.Repair != repair || plan.ReviewOnly || task.Feedback != before || task.Source != "issue" {
				t.Errorf("retry changed phase: repair=%t feedback=%q, want repair=%t feedback=%q", plan.Repair, task.Feedback, repair, before)
			}
			models.calls, models.unavailable, models.bad = nil, false, ""
			previous := task.Attempt
			if !x.step(t.Context()) || task.Status != "awaiting_approval" || task.Attempt != previous+1 ||
				len(x.db.Pending) != 1 || len(repo.publications) != 0 || models.tests != task.Attempt {
				t.Fatal("retry skipped testing or approval", task.Status, task.Error, models.calls)
			}
			want := "QA"
			if repair {
				want = "second"
			}
			reviews := []string{"review", want}
			if tc.parallel && len(models.calls) >= 2 {
				slices.Sort(models.calls[2:])
				slices.Sort(reviews)
			}
			if !slices.Equal(models.calls, append([]string{"plan", "code"}, reviews...)) {
				t.Fatal("wrong review roles", models.calls, "wanted", reviews)
			}
			checkCallSpend(t, tc.cost+.0004, task.Cost, x.db.Spent, x.db.RepoSpend[task.Repo])
			checkCallSpend(t, 0, x.reserved)
			callSnapshot(t, x)
		})
	}
}

func TestReviewRetryOutageExistingPR(t *testing.T) {
	e, f, task := queuedCorrection(t)
	applyPolicy(t, e, autoReviewPolicy)
	models := &reviewModels{unavailable: true}
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: models}}
	before := task.Feedback
	task.Max = task.Attempt + 1
	if !e.step(t.Context()) || task.Status != "failed" || before == "" || task.Feedback != before ||
		len(e.db.ReviewCandidates) != 0 || len(f.publications) != 1 || !slices.Equal(models.calls, []string{"plan", "code", "review", "fallback"}) {
		t.Fatal("expected the final review to stop without a new publication", task.Status, task.Error, models.calls)
	}
	x := restartForReviewPhaseRetry(t, e, task)
	if got := x.find(task.ID); got.Feedback != before || !got.ManualRepair {
		t.Fatal("manual retry replaced repair instructions with an outage", got.Feedback)
	}
}
