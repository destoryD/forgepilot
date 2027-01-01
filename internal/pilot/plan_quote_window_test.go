package pilot

import (
	"fmt"
	"testing"
)

func TestGoalPlanningQuoteWindow(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	first := planningRequest(t, e)
	quote := func(req PlanRequest) PlanRequest {
		t.Helper()
		q, err := e.PreviewPlan(req.PlanInput)
		if err != nil || q.Revision == "" {
			t.Fatal("preview", err)
		}
		req.Revision = q.Revision
		return req
	}
	next := func(n int) PlanRequest {
		t.Helper()
		req := first
		req.Key = fmt.Sprintf("plan-window-request-%03d", n)
		req.Title = fmt.Sprintf("Independent plan %d", n)
		return quote(req)
	}
	var paid int
	var spent float64
	check := func() {
		t.Helper()
		if int(f.requests.Load()) != paid || e.db.Spent != spent || e.db.RepoSpend[first.Repo] != spent ||
			e.db.RoleSpend["planner"] != spent || e.reserved != 0 || len(e.db.Access.Audit) != paid ||
			len(e.db.Plans) != min(paid, planHistoryLimit) {
			t.Fatalf("after %d authorizations: requests=%d global=%f repo=%f planner=%f reserved=%f audits=%d receipts=%d, want spend=%f",
				paid, f.requests.Load(), e.db.Spent, e.db.RepoSpend[first.Repo], e.db.RoleSpend["planner"],
				e.reserved, len(e.db.Access.Audit), len(e.db.Plans), spent)
		}
	}
	authorize := func(req PlanRequest) {
		t.Helper()
		got, err := e.DecomposeGoal(t.Context(), req)
		if err != nil || got.Replayed || got.Estimated || got.Cost != .00036 || len(got.Steps) != 2 {
			t.Fatalf("authorization %d: %+v %v", paid+1, got, err)
		}
		paid++
		spent += got.Cost
		check()
	}
	retry := func(req PlanRequest, retained bool) {
		t.Helper()
		before := digest(e.db.Plans)
		got, err := e.DecomposeGoal(t.Context(), req)
		if retained {
			if err != nil || !got.Replayed || got.Cost != .00036 || len(got.Steps) != 2 {
				t.Fatalf("retained request did not replay: %+v %v", got, err)
			}
		} else if err == nil {
			t.Errorf("evicted request accepted after %d charges: replayed=%v cost=%f", paid, got.Replayed, got.Cost)
		}
		check()
		if digest(e.db.Plans) != before {
			t.Fatal("retry changed the receipt window")
		}
	}

	authorize(first)
	second := next(2)
	authorize(second)
	for i := 3; i < planHistoryLimit; i++ {
		authorize(next(i))
	}
	if quote(first).Revision != first.Revision {
		t.Fatal("unrelated plans invalidated a quote before the window filled")
	}
	authorize(next(planHistoryLimit))
	retry(first, true)
	latest := next(planHistoryLimit + 1)
	authorize(latest)
	retry(second, true)
	retry(latest, true)
	retry(first, false)

	// A fresh preview and new authorization for the original brief can
	// intentionally pay once. This evicts the next oldest receipt.
	renewed := quote(first)
	renewed.Key = "plan-window-renewed"
	if renewed.Revision == first.Revision {
		t.Fatal("eviction did not retire the old authorization")
	}
	authorize(renewed)
	retry(second, false)
	retry(renewed, true)
	// The new authorization was issued while full. It too must expire
	// when displaced, even though the receipt count no longer changes.
	for range planHistoryLimit - 1 {
		authorize(next(paid + 1))
	}
	retry(renewed, true)
	authorize(next(paid + 1))
	retry(renewed, false)
	retry(first, false)
}
