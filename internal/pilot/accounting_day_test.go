package pilot

import (
	"context"
	"testing"
	"time"
)

// The persisted day is ahead of the host, as after a backward wall-clock
// correction across midnight. No process-global fake clock is needed.
func TestAccountingDayPRAndSpending(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"daily_prs":1}`)
	if !e.step(t.Context()) || e.db.PRs != 1 || e.db.Spent <= 0 || len(f.publications) != 1 {
		t.Fatal("first publication missing")
	}
	if err := e.Create("demo/checkout", "independent change", ""); err != nil {
		t.Fatal(err)
	}
	quotaIndependentPatch(t, e, f)
	day := now().AddDate(0, 0, 1).Format(time.DateOnly)
	e.db.Day = day
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	spent := e.db.Spent
	before := digest(e.db)
	m, a := e.Metrics(), e.AllowanceStatus()
	if m.Spent != spent || m.DailyPRs != 1 || m.DailyTasks != 2 || a.Day != day || a.Spent != spent {
		t.Errorf("projected usage diverged from %s: metrics=%v/%v/%v, allowance=%s/%v", day, m.Spent, m.DailyPRs, m.DailyTasks, a.Day, a.Spent)
	}
	if digest(e.db) != before {
		t.Fatal("read-only projection mutated counters")
	}
	e.Changes()
	if e.step(t.Context()) || len(f.publications) != 1 || e.db.Day != day || e.db.PRs != 1 || e.db.Spent != spent || e.db.Today != 2 {
		t.Fatalf("reused the daily allowance: %s, %d PR writes, %d tasks, cost=%v", e.db.Day, len(f.publications), e.db.Today, e.db.Spent)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.db.Day != day || x.db.PRs != 1 || x.db.Today != 2 || x.db.Spent != spent || x.step(t.Context()) {
		t.Fatalf("restart forgot the higher accounting day: day=%s PRs=%d tasks=%d cost=%v status=%s", x.db.Day, x.db.PRs, x.db.Today, x.db.Spent, x.db.Tasks[0].Status)
	}
}

func TestAccountingDayPreviews(t *testing.T) {
	e := offline(t)
	day := now().AddDate(0, 0, 1).Format(time.DateOnly)
	e.db.Day, e.db.Today = day, e.cfg.Daily-2
	req := manualBatch("one")
	bulk, err := e.BulkTasks(AdminEntry(), req, true)
	if err != nil || bulk.Remaining != 2 || !bulk.Ready {
		t.Fatal("bulk preview", bulk, err)
	}
	req.PreviewID = bulk.PreviewID
	if v, err := e.BulkTasks(AdminEntry(), req, false); err != nil || v.Created != 1 {
		t.Fatal("bulk commit", v, err)
	}
	scan := selectionPreview(t, e, "")
	if scan.Remaining != 1 || len(scan.Items) == 0 {
		t.Fatal("scan preview", scan)
	}
	if v, err := e.SelectScan(t.Context(), AdminEntry(), pickDiscovery(scan, 1)); err != nil || v.Created != 1 {
		t.Fatal("scan commit", v, err)
	}
	if e.db.Today != e.cfg.Daily || e.db.Day != day || e.Create(e.cfg.Repos[0].Name, "one too many", "") == nil {
		t.Fatal("task admission reopened after clock correction")
	}
}

func TestAccountingDayRecovery(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	if err := e.Create("test/project", "independent task", ""); err != nil {
		t.Fatal(err)
	}
	day := now().AddDate(0, 0, 1).Format(time.DateOnly)
	e.db.Day = day
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	offer, _, err := e.startPlan(ctx, cancel, planningRequest(t, e))
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshotWriter(t, e)
	for range 2 {
		x, _ := bootCallSnapshot(t, e, raw)
		if x.db.Day != day || x.db.Plans[0].Call.Status != "interrupted" || x.db.Tasks[0].Status != "failed" || x.step(t.Context()) {
			t.Fatal("interrupted work was reassigned or replayed", x.db.Day)
		}
		writer := e.cfg.route(false).writer.callEstimate()
		checkCallSpend(t, offer.Estimate, x.db.RoleSpend["planner"])
		checkCallSpend(t, writer, x.db.RoleSpend["main"], x.db.Tasks[0].Cost)
		checkCallSpend(t, writer+offer.Estimate, x.db.Spent, x.db.RepoSpend["test/project"])
		raw = callSnapshot(t, x)
	}
}

func TestAccountingDayWorkflow(t *testing.T) {
	e, _ := liveHarness(t)
	e.db.Day = now().AddDate(0, 0, 1).Format(time.DateOnly)
	e.db.Spent, e.db.RoleSpend = 1, map[string]float64{"reviewer": 1}
	req := workflowInput(t, e, "", `{"agents":{"reviewer":{"daily_usd":1}}}`)
	checkWorkflowSlots(t, e, req, [4]string{"reviewer", "reviewer", "reviewer", "reviewer"})
}
