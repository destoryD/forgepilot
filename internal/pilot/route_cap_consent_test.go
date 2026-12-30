package pilot

import (
	"fmt"
	"slices"
	"testing"
)

// A review can be authorized on one version, wait in the queue, then be
// claimed on another. The old grant covered only the cheaper default team.
func TestRouteCapPrecisionReviewConsent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cap     float64
		changed bool
	}{
		{"changed", .305536, true},
		{"unchanged", .305535, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, m := startReview(t, fmt.Sprintf(`{
                "input_per_million_usd":2,"output_per_million_usd":10,
                "workflow":{"pause_review_failure":true},
                "agents":{"main":{"model":"code","input_per_million_usd":0.1,"output_per_million_usd":0.1},
                    "reviewer":{"model":"review","input_per_million_usd":1},
                    "specialists":[{"name":"QA","model":"QA","enabled":true,"stage":"review","context_kib":65}]},
                "model_routes":[{"source":"issue","max_attempt_usd":%g,
                    "reviewer":{"model":"routed","input_per_million_usd":2}}]}`, tc.cap))
			task := e.db.Tasks[0]
			if !e.step(t.Context()) || task.Status != "failed" || !slices.Equal(m.calls, []string{"code", "review"}) {
				t.Fatal(task.Status, task.Error, m.calls)
			}
			// Before compensated cap checks, both rules fell back to the
			// default reviewer. A new quote can now admit the first rule.
			prices := e.cfg.routeEstimates().prices
			if prices[1].reviewFirst <= tc.cap || prices[0].reviewFirst != .237344 {
				t.Fatal("expected legacy fallback", prices)
			}
			id := task.ID
			stale := reviewQuote(t, e)
			want := .237344
			model := "review"
			if tc.changed {
				want, model = tc.cap, "routed"
			}
			if stale.EstimateUSD != want {
				t.Fatal("unexpected new quote", stale)
			}
			enqueueReview(t, e)
			c := e.db.ReviewCandidates[id]
			if (c.AuthorizedRevision != e.revision()) != tc.changed {
				t.Error("new grant is not compatible with the expected downgrade decision")
			}
			// Restore a previous release's authorization, which was bound
			// solely to the configuration, with all task bytes unchanged.
			c.AuthorizedRevision = e.revision()
			e.db.ReviewCandidates[id] = c
			if err := e.save(); err != nil {
				t.Fatal(err)
			}
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			if tc.changed {
				job := x.find(id)
				saved := x.db.ReviewCandidates[id]
				if job.Status != "failed" || job.ReviewSource != 0 || saved.AuthorizedRevision != "" || !saved.matches(job) ||
					x.step(t.Context()) || x.db.Spent != e.db.Spent || x.reserved != 0 {
					t.Fatal("old grant allowed a changed review", job.Status, job.Error, reviewQuote(t, x))
				}
				if e.reviewQuoteLocked(AdminEntry(), task) != nil || e.step(t.Context()) || task.Status != "failed" ||
					len(m.calls) != 2 || e.reserved != 0 {
					t.Fatal("live queue accepted a stale authorization")
				}
				if x.RetryReview(AdminEntry(), id, ReviewRetryInput{stale.Revision, true}) == nil {
					t.Fatal("accepted pre-restart confirmation")
				}
				enqueueReview(t, x)
			}
			// A refreshed authorization must survive another restart. The
			// unchanged fallback must not have required another confirmation.
			y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
			q := reviewQuote(t, y)
			if !q.Queued || q.EstimateUSD != want {
				t.Fatal(q)
			}
			y.models, y.forge = e.models, repo
			m.unavailable = false
			if !y.step(t.Context()) || y.find(id).Status != "awaiting_approval" || len(repo.publications) != 0 ||
				!slices.Equal(m.calls, []string{"code", "review", model, "QA"}) {
				t.Fatal("wrong reviewer after restart", y.find(id).Status, y.find(id).Error, m.calls)
			}
		})
	}
}
