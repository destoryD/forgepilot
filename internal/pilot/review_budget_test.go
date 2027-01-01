package pilot

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// The routed review fits the route cap by itself. Adding a writer makes
// the normal first and repair attempts select the cheaper default team.
func budgetReviewFixture(t *testing.T, global, repo float64) (*Engine, *reviewRepo, *reviewModels) {
	t.Helper()
	e, f, m := startReview(t, fmt.Sprintf(`{
		"daily_usd":%g,"workflow":{"pause_review_failure":true},
		"agents":{"main":{"model":"code"},"reviewer":{"model":"review"}},
		"model_routes":[{"repo":"demo/checkout","max_attempt_usd":0.72,
			"reviewer":{"model":"routed","input_per_million_usd":10,"output_per_million_usd":10}}]}`, global))
	e.cfg.Repos[0].DailyUSD = repo
	if err := e.cfg.Validate(); err != nil {
		t.Fatal("existing deployment should remain valid", err)
	}
	job := e.db.Tasks[0]
	prices := e.cfg.routeEstimates()
	for _, repair := range []bool{false, true} {
		full := prices.selectStage(job.Repo, job.Source, "simple", repair, false)
		review := prices.selectStage(job.Repo, job.Source, "simple", repair, true)
		if full.Blocked || full.Route != 0 || full.MatchedRoute != 1 || math.Abs(full.AttemptUSD-.129728) > 1e-12 ||
			review.Blocked || review.Route != 1 || math.Abs(review.AttemptUSD-.69728) > 1e-12 {
			t.Fatal("unexpected initial and review route estimates", full, review)
		}
	}
	if !e.step(t.Context()) || job.Status != "failed" || len(e.db.ReviewCandidates) != 1 ||
		!slices.Equal(m.calls, []string{"code", "review"}) || len(f.publications) != 0 {
		t.Fatal("missing retained patch", job.Status, job.Error, m.calls)
	}
	return e, f, m
}

func TestReviewBudgetFixedCeiling(t *testing.T) {
	for _, tc := range []struct {
		scope        string
		global, repo float64
	}{
		{"全局", .5, 0}, {"仓库", 1, .5},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			e, _, m := budgetReviewFixture(t, tc.global, tc.repo)
			job := e.db.Tasks[0]
			before := digest(e.db)
			q := reviewQuote(t, e)
			if q.EstimateUSD != .69728 || q.Revision != "" || q.Queued || !strings.Contains(q.BlockedReason, tc.scope+"每日预算") {
				t.Fatal("permanent block was actionable or mispriced", q)
			}
			for _, revision := range []string{"", strings.Repeat("a", 64)} {
				err := e.RetryReview(AdminEntry(), job.ID, ReviewRetryInput{revision, true})
				if err == nil || err.Error() != q.BlockedReason {
					t.Fatal("missing safe reason", err)
				}
			}
			if e.step(t.Context()) || digest(e.db) != before || e.reserved != 0 || len(m.calls) != 2 || len(e.db.Inflight) != 0 {
				t.Fatal("blocked quote changed state or charged a model")
			}
			callSnapshot(t, e)
		})
	}
}

func TestReviewBudgetExistingGrant(t *testing.T) {
	e, _, m := budgetReviewFixture(t, .5, 0)
	job := e.db.Tasks[0]
	// Recreate a same-revision authorization made by the previous version.
	c := e.db.ReviewCandidates[job.ID]
	c.AuthorizedRevision = e.revision()
	e.db.ReviewCandidates[job.ID] = c
	job.Error, job.ReviewSource, job.Max = "", sourceAttempt(job.Attempt), job.Attempt+1
	job.move("queued", "previous authorization")
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
	check := func(engine *Engine) {
		t.Helper()
		current := engine.find(job.ID)
		saved := engine.db.ReviewCandidates[job.ID]
		if current.Status != "failed" || current.ReviewSource != 0 || current.Attempt != 1 || saved.AuthorizedRevision != "" ||
			!saved.matches(current) || engine.db.Spent != job.Cost || engine.reserved != 0 || len(engine.active) != 0 ||
			!strings.Contains(current.Error, "全局每日预算") || reviewQuote(t, engine).Revision != "" {
			t.Fatal("old authorization not safely retired", current.Status, current.Error)
		}
		callSnapshot(t, engine)
	}
	check(x)
	if x.step(t.Context()) || e.step(t.Context()) || len(m.calls) != 2 || len(xf.requested) != 0 {
		t.Fatal("bypassed the fixed budget")
	}
	check(e)
	applyPolicy(t, x, `{"daily_usd":1}`)
	if x.step(t.Context()) || reviewQuote(t, x).BlockedReason != "" {
		t.Fatal("raising a budget must require fresh consent")
	}
	enqueueReview(t, x)
}

func TestReviewBudgetWaitsForNextDay(t *testing.T) {
	for _, scope := range []string{"global", "repo", "role"} {
		t.Run(scope, func(t *testing.T) {
			global, repo := 1.0, 0.0
			switch scope {
			case "global":
				global = .69728
			case "repo":
				repo = .69728
			}
			e, f, m := budgetReviewFixture(t, global, repo)
			if scope == "role" {
				e.cfg.Team.Reviewer.DailyUSD = .69728
				e.db.Spent += .01
				e.db.RepoSpend["demo/checkout"] += .01
				e.db.RoleSpend["reviewer"] += .01
			}
			job := e.db.Tasks[0]
			enqueueReview(t, e)
			if e.step(t.Context()) || job.Status != "queued" || job.Attempt != 1 || reviewQuote(t, e).BlockedReason != "" || len(m.calls) != 2 {
				t.Fatal("temporary shortage was not queued", scope)
			}
			m.calls, m.tests, m.unavailable = nil, 0, false
			e.db.Day = "2000-01-01"
			if !e.step(t.Context()) || !slices.Equal(m.calls, []string{"routed"}) || m.tests != 1 || job.Status != "awaiting_approval" ||
				e.db.Spent != .001 || e.reserved != 0 || len(f.publications) != 0 {
				t.Fatal("wrong route, charge or approval after rollover", scope, m.calls, job.Status, job.Error, e.db.Spent)
			}
		})
	}
}

func TestReviewBudgetMatchesRoleAndDailyGates(t *testing.T) {
	e, _, _ := budgetReviewFixture(t, 1, 0)
	cfg := e.cfg
	choice := cfg.routeEstimates().selectStage("demo/checkout", "issue", "simple", false, true)
	for i := range 4 {
		cfg.Budget = choice.AttemptUSD
		for range i {
			cfg.Budget = math.Nextafter(cfg.Budget, 0)
		}
		if (cfg.reviewBudgetBlock("demo/checkout", "manual", false, choice) == "") != canReserveDaily(0, choice.AttemptUSD, cfg.Budget) {
			t.Fatal("quote and daily gates use different precision", i)
		}
	}
	cfg.Budget = 1
	cfg.Team.Reviewer.DailyUSD = .5
	if cfg.Validate() == nil || !strings.Contains(cfg.reviewBudgetBlock("demo/checkout", "manual", false, choice), "角色每日预算") {
		t.Fatal("routed daily role cap ignored")
	}
	cfg.Team.Reviewer.DailyUSD, cfg.Team.Reviewer.AttemptUSD = 0, .5
	if cfg.Validate() == nil || !strings.Contains(cfg.reviewBudgetBlock("demo/checkout", "manual", false, choice), "角色单次预算") {
		t.Fatal("routed attempt cap ignored")
	}
}
