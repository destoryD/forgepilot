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

func TestReviewRetryPhaseAfterAuthError(t *testing.T) {
	for _, mode := range []string{"first", "repair", "parallel-503", "exhausted"} {
		t.Run(mode, func(t *testing.T) {
			// HTTP 401 is not eligible for patch reuse, even with early pause
			// configured and every other failed reviewer reporting HTTP 503.
			policy := strings.Replace(autoReviewPolicy, `"pause_review_failure":false`, `"pause_review_failure":true`, 1)
			if mode == "parallel-503" {
				policy = strings.Replace(policy, `,"depends_on":["审查"]`, "", 1)
			}
			e, repo, models := startReview(t, policy)
			task := e.db.Tasks[0]
			cost := .0003
			role := "QA"
			if mode == "repair" {
				models.unavailable, models.bad = false, "refusal"
				if !e.step(t.Context()) || task.Status != "queued" || !strings.Contains(task.Feedback, "logic bug") {
					t.Fatal("expected an initial refusal", task.Status)
				}
				task.Next, cost, role = time.Time{}, .0007, "second"
			} else if mode == "exhausted" {
				task.Max = 1
			} else if mode == "parallel-503" {
				cost = .0002
			}
			before := task.Feedback
			models.calls, models.unavailable, models.bad = nil, mode == "parallel-503", "unauthorized"
			if !e.step(t.Context()) || !slices.Contains(models.calls, role) || len(e.db.ReviewCandidates) != 0 ||
				len(e.db.Pending) != 0 || len(repo.publications) != 0 {
				t.Fatal("failed review authorized a patch", task.Status, task.Error, models.calls)
			}
			checkCallSpend(t, cost, task.Cost, e.db.Spent)
			var x *Engine
			if mode == "exhausted" {
				x = restartForReviewPhaseRetry(t, e, task)
			} else {
				if task.Status != "queued" || task.Next.IsZero() {
					t.Fatal("expected existing retry policy", task.Status)
				}
				x, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
			}
			x.models, x.forge = e.models, repo
			task = x.find(task.ID)
			if task.Feedback != before {
				t.Errorf("review failure replaced feedback: got %q, want %q", task.Feedback, before)
			}
			task.Next = time.Time{}
			models.calls, models.unavailable, models.bad = nil, false, ""
			if !x.step(t.Context()) || task.Status != "awaiting_approval" || len(x.db.Pending) != 1 ||
				len(repo.publications) != 0 || len(models.calls) != 4 || !slices.Contains(models.calls, "review") || !slices.Contains(models.calls, role) {
				t.Fatal("retry changed the required reviewers", task.Status, task.Error, models.calls, role)
			}
			checkCallSpend(t, cost+.0004, task.Cost, x.db.Spent)
			checkCallSpend(t, 0, x.reserved)
			callSnapshot(t, x)
		})
	}
}

func TestReviewRetryRoleBudgetAfterClaim(t *testing.T) {
	const policy = `{"require_approval":true,"agents":{"main":{"model":"code"},"reviewer":{"model":"review"},
		"specialists":[{"enabled":true,"stage":"review","name":"QA","model":"QA","when":"first","daily_usd":0.14}]}}`
	e, repo, models := startReview(t, policy)
	models.unavailable = false
	if err := e.Create(e.db.Tasks[0].Repo, "Second task", ""); err != nil {
		t.Fatal(err)
	}
	// Both claims fit the daily limit. The first reviewer then reports
	// greater usage than estimated before the second reaches its QA call.
	sub, first := callJob(t, e)
	other, second := callJob(t, e)
	normal := e.models
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
		res, err := models.RoundTrip(r)
		if err == nil && models.calls[len(models.calls)-1] == "QA" {
			res.Body.Close()
			return catalogResponse(200, `{"choices":[{"message":{"content":"{\"approved\":false,\"feedback\":\"revise\"}"}}],"usage":{"prompt_tokens":80000,"completion_tokens":20}}`), nil
		}
		return res, err
	})}}
	e.work(t.Context(), sub, first)
	if e.find(first.ID).Status != "queued" || e.Action(first.ID, "pause") != nil {
		t.Fatal("first task did not receive its refusal")
	}
	checkCallSpend(t, .08002, e.db.RoleSpend["specialist:1"])
	e.models, models.calls = normal, nil
	e.work(t.Context(), other, second)
	job := e.find(second.ID)
	if job.Status != "queued" || !slices.Equal(models.calls, []string{"code", "review"}) ||
		len(e.db.ReviewCandidates) != 0 || len(e.db.Pending) != 0 || len(repo.publications) != 0 {
		t.Fatal("unexpected dispatch after overage", job.Status, job.Error, models.calls)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models, x.forge = normal, repo
	job = x.find(second.ID)
	job.Next, models.calls = time.Time{}, nil
	if x.step(t.Context()) || job.Feedback != "" || len(models.calls) != 0 || job.Attempt != 1 {
		t.Fatal("role budget failure bypassed mandatory QA", job.Status, job.Feedback, models.calls)
	}
	applyPolicy(t, x, strings.Replace(policy, "0.14", "0.20", 1))
	if !x.step(t.Context()) || job.Status != "awaiting_approval" || !slices.Equal(models.calls, []string{"code", "review", "QA"}) ||
		len(x.db.Pending) != 1 || len(repo.publications) != 0 {
		t.Fatal("budget recovery did not restore the full review", job.Status, job.Error, models.calls)
	}
	checkCallSpend(t, .0005, job.Cost)
	checkCallSpend(t, .08012, x.db.RoleSpend["specialist:1"])
	checkCallSpend(t, 0, x.reserved)
	callSnapshot(t, x)
}

func TestReviewRetryPhaseAfterRouteCap(t *testing.T) {
	e, repo := liveHarness(t)
	e.models = auditOverageModel{repo}
	applyPolicy(t, e, `{"require_approval":true,
		"agents":{"specialists":[{"enabled":true,"stage":"review","name":"QA","when":"first"}]},
		"model_routes":[{"source":"issue","max_attempt_usd":0.25,"main":{"model":"routed"}}]}`)
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, errRouteCap.Error()) ||
		len(job.Calls) != 1 || len(e.db.ReviewCandidates) != 0 || len(repo.publications) != 0 {
		t.Fatal("expected a route cap stop before review", job.Status, job.Error)
	}
	checkCallSpend(t, .15, job.Cost, e.db.Spent)
	x := restartForReviewPhaseRetry(t, e, job)
	task := x.find(job.ID)
	if task.Feedback != "" || !x.step(t.Context()) || task.Status != "awaiting_approval" ||
		len(task.Calls) != 4 || task.Calls[3].Name != "QA" || len(x.db.Pending) != 1 {
		t.Fatal("route cap stop skipped first-only review", task.Status, task.Error, task.Feedback)
	}
	callSnapshot(t, x)
}
