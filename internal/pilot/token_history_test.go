package pilot

import (
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestTokenHistoryLegacyTaskGap(t *testing.T) {
	e, _ := liveHarness(t)
	at := time.Date(now().Year()+1, 3, 1, 1, 0, 0, 0, time.UTC)
	e.dayAt(at)
	task := e.db.Tasks[0]
	// As in TestRepoSpendMigration, the daily ledger can recover more
	// than the dated receipts. The difference cannot be assigned a day.
	task.Created, task.Updated, task.Cost = at, at, 3
	task.Status, task.Attempt, task.Archived = "failed", 1, true
	task.Calls = []CallRecord{{Time: at, Attempt: 1, Stage: "code", Cost: 1, Estimated: true, Status: "failed"}}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	e, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
	checkCallSpend(t, 3, e.db.Spent, e.db.RepoSpend[task.Repo])
	viewer := reportDelegate(t, e, "viewer", task.Repo)
	before := digest(e.db)
	for _, a := range []AccessEntry{AdminEntry(), viewer} {
		h := readTokenHistory(t, e, a)
		if !h.Partial || len(h.Rows) != 1 || h.Rows[0].Cost != 1 || h.Rows[0].Calls != 1 ||
			h.Rows[0].Estimated != 1 || h.Rows[0].Missing != 1 || h.Rows[0].Failed != 1 {
			t.Fatalf("gap was hidden or synthesized: %+v", h)
		}
		tag := a.ViewTag(e.revisionPulse.tag)
		old := `"tokens.` + digest([]any{"token-history-v2", tag, a.ID, a.sessionID, a.Role, a.Scope, a.Repositories, e.db.Day}) + `"`
		fresh, err := e.TokenHistoryView(a, old)
		if err != nil || fresh.Body == nil || fresh.ETag == old || fresh.StateTag != tag {
			t.Fatal("prior history semantics reused", err)
		}
		if cached, err := e.TokenHistoryView(a, fresh.ETag); err != nil || cached.Body != nil {
			t.Fatal("fresh history could not be revalidated", err)
		}
	}
	if digest(e.db) != before {
		t.Fatal("history read changed the ledger")
	}
}

func TestTokenHistoryTaskGapWindow(t *testing.T) {
	e, _ := liveHarness(t)
	viewer := reportDelegate(t, e, "viewer", e.db.Tasks[0].Repo)
	at := time.Date(now().Year()+1, 3, 1, 0, 0, 0, 0, time.UTC)
	e.dayAt(at)
	first := at.AddDate(0, 0, 1-tokenHistoryDays)
	expired := first.Add(-time.Nanosecond)
	call := func(when time.Time, cost float64) CallRecord {
		return CallRecord{Time: when, Cost: cost, Status: "ok", Usage: agent.Usage{Input: 1}}
	}
	task := e.db.Tasks[0]
	for _, tc := range []struct {
		name             string
		created, updated time.Time
		cost             float64
		calls            []CallRecord
		gap              bool
	}{
		{"no receipts", first, first, 1e-20, nil, true},
		{"expired", expired, expired, 2, nil, false},
		{"recent activity", expired, first, 2, nil, true},
		{"recent receipt", expired, expired, 2, []CallRecord{call(at, 1)}, true},
		{"undated", time.Time{}, time.Time{}, 1, nil, true},
		{"no lifetime total", first, at, 0, []CallRecord{call(at, 1)}, false},
		{"all dates reconciled", expired, at, 3, []CallRecord{call(expired, 2), call(at, 1)}, false},
		{"across months", first, at, 3, []CallRecord{call(at.Add(-time.Second), 1), call(at, 1)}, true},
		{"sum noise", first, at, .30000000000000004, []CallRecord{call(at, .3)}, false},
		{"rounding tie", first, at, .0800005, []CallRecord{call(at, .08000049999999999)}, false},
		{"microdollar", first, at, .000001, []CallRecord{call(at, .00000099999999)}, true},
		{"visible boundary", first, at, 50.000000500001, []CallRecord{call(at, 50.000000499999)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task.Created, task.Updated, task.Cost, task.Calls = tc.created, tc.updated, tc.cost, tc.calls
			h := readTokenHistory(t, e, viewer)
			if h.Partial != tc.gap || len(tc.calls) == 0 && len(h.Rows) != 0 {
				t.Fatalf("unexpected coverage: %+v", h)
			}
		})
	}
	task.Created, task.Updated = at, at
	task.Repo, task.Cost, task.Calls = "other/project", 1, nil
	if !readTokenHistory(t, e, AdminEntry()).Partial || readTokenHistory(t, e, viewer).Partial {
		t.Fatal("a private gap must affect only authorized history")
	}
}
