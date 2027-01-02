package pilot

import (
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// The last ledger observation predates midnight, but settlement has crossed
// it. Keep both simulated days ahead of the host for deterministic reads.
func TestChargeDayMidnight(t *testing.T) {
	for _, planning := range []bool{false, true} {
		name, slot, stage := "主 Agent", "main", "code"
		if planning {
			name, slot, stage = "规划", "planner", "goal"
		}
		t.Run(slot, func(t *testing.T) {
			e, _ := liveHarness(t)
			task := e.db.Tasks[0]
			id := task.ID
			if planning {
				id = planClaim
			}
			const paid = 0.125
			at := time.Date(now().Year()+1, 1, 1, 0, 0, 0, 1, time.UTC)
			day := at.Format(time.DateOnly)
			e.dayAt(at.Add(-2 * time.Nanosecond))
			e.db.Spent = 1
			e.db.RepoSpend = map[string]float64{task.Repo: 1}
			e.db.RoleSpend = map[string]float64{slot: 1}
			e.allowance.claims = map[string]map[string]*roleHold{id: {name: {slot: slot, remaining: 0.25}}}
			rec := CallRecord{Name: name, Stage: stage, Status: "ok", Attempt: 1,
				Cost: paid, Usage: agent.Usage{Input: 6, Output: 2}}
			if release := e.settleChargeLocked(id, task.Repo, &rec, 0.25, at); release != 0.25 {
				t.Fatal("lost reservation", release)
			}
			if planning {
				e.db.Plans = []planReceipt{{PlanRecord: PlanRecord{Repo: task.Repo, Call: rec}}}
			} else {
				e.appendCall(task, rec)
			}
			e.dayAt(at.Add(time.Second))
			if !rec.Time.Equal(at) || e.db.Day != day || e.db.Spent != paid || e.db.RepoSpend[task.Repo] != paid || e.db.RoleSpend[slot] != paid {
				t.Fatalf("receipt %v day %s global %v repo %v role %v", rec.Time, e.db.Day, e.db.Spent, e.db.RepoSpend, e.db.RoleSpend)
			}
			h := readTokenHistory(t, e, AdminEntry())
			if h.Day != day || len(h.Rows) != 1 || h.Rows[0].Day != day || h.Rows[0].Cost != paid || h.Rows[0].Calls != 1 {
				t.Fatalf("receipt and ledger disagree: %+v", h)
			}
			// A backward correction must not reopen yesterday's allowance.
			e.allowance.claims[id][name].remaining = 0.25
			e.settleChargeLocked(id, task.Repo, &rec, 0.25, at.Add(-time.Hour))
			if !rec.Time.Equal(at.Truncate(24*time.Hour)) || e.db.Day != day ||
				e.db.Spent != 2*paid || e.db.RepoSpend[task.Repo] != 2*paid || e.db.RoleSpend[slot] != 2*paid {
				t.Fatal("clock rollback reopened a previous accounting day", rec.Time, e.db.Day, e.db.Spent)
			}
		})
	}
}
