package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

type limitedIssues struct {
	*recorder
	scans int
}

func (f *limitedIssues) Issues(context.Context, string, string) ([]forge.Issue, error) {
	f.scans++
	var issues []forge.Issue
	for i := 9; i < 19; i++ {
		// #9 is already in the live harness. A duplicate appearing twice
		// within this response must not use a second seat either.
		item := forge.Issue{Number: i, Title: fmt.Sprintf("issue %d", i)}
		issues = append(issues, item, item)
	}
	return issues, nil
}

func addCappedSchedule(t *testing.T, e *Engine, cron string, limit int) string {
	t.Helper()
	req := scheduleRequest("issue", cron)
	req.MaxNewTasks, req.ConfirmLive = scheduleLimit{limit, true}, true
	id, err := e.UpdateSchedule(req)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestScheduleLimitAtAdmission(t *testing.T) {
	for _, tc := range []struct{ global, plan, count int }{
		{0, 1, 1}, {0, 0, 9}, {3, 0, 3}, {2, 5, 2}, {5, 2, 2}, {10000, 10000, 9},
	} {
		t.Run(fmt.Sprintf("global%d-plan%d", tc.global, tc.plan), func(t *testing.T) {
			e, recorder := liveHarness(t)
			f := &limitedIssues{recorder: recorder}
			e.forge = f
			applyPolicy(t, e, fmt.Sprintf(`{"workflow":{"scan_limit":%d}}`, tc.global))
			id := addCappedSchedule(t, e, "* * * * *", tc.plan)
			at := scheduleMinute()
			tick(e, t.Context(), at)
			tick(e, t.Context(), at)
			v := e.ScheduleBoard()
			plan := v.Schedules[0]
			if v.ScanLimit != tc.global || plan.EffectiveLimit != stricterScanLimit(tc.global, tc.plan) ||
				plan.ID != id || plan.LastAdded != tc.count || plan.LastStatus != "ok" || f.scans != 1 ||
				len(e.db.Tasks) != 1+tc.count || e.db.Today != 1+tc.count || len(recorder.requested) != 0 {
				t.Fatalf("unexpected plan %+v, %d scans, %d tasks", plan, f.scans, len(e.db.Tasks))
			}
			x, fx := bootCallSnapshot(t, e, callSnapshot(t, e))
			after := x.ScheduleBoard().Schedules[0]
			if after.MaxNewTasks != plan.MaxNewTasks || after.Revision == plan.Revision || after.LastAdded != tc.count {
				t.Fatal("restart lost cap or retained stale edit", after)
			}
			g := &limitedIssues{recorder: fx}
			x.forge = g
			tick(x, t.Context(), at)
			if g.scans != 0 {
				t.Fatal("replayed a claimed minute")
			}
			tick(x, t.Context(), at.Add(time.Minute))
			if g.scans != 1 || x.ScheduleBoard().Schedules[0].LastAdded != min(tc.count, 9-tc.count) {
				t.Fatal("did not resume with next distinct issues")
			}
		})
	}
}

// The displayed group is a read-only projection for that plan's next
// occurrence. A more frequent peer may run earlier and again at this minute.
func TestScheduleNextGroupMatchesAdmission(t *testing.T) {
	for _, tc := range []struct{ global, frequent, hourly, limit int }{
		{0, 0, 0, 0}, {0, 1, 4, 1}, {0, 4, 1, 1}, {2, 4, 5, 2}, {9, 0, 5, 5},
	} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			e, recorder := liveHarness(t)
			f := &limitedIssues{recorder: recorder}
			e.forge = f
			applyPolicy(t, e, fmt.Sprintf(`{"workflow":{"scan_limit":%d}}`, tc.global))
			addCappedSchedule(t, e, "*/5 * * * *", tc.frequent)
			id := addCappedSchedule(t, e, "0 * * * *", tc.hourly)
			// A future edit timestamp pins both projections to a fixed hour
			// even when the test starts just before an hour boundary.
			from := now().UTC().Truncate(time.Hour).Add(2 * time.Hour)
			for i := range e.db.Schedules {
				e.db.Schedules[i].Updated = from
			}
			before := callSnapshot(t, e)
			view := e.ScheduleBoard().Schedules
			frequent, hourly := view[0], view[1]
			if !frequent.Next.Equal(from.Add(5*time.Minute)) || frequent.NextGroup != nil ||
				!hourly.Next.Equal(from.Add(time.Hour)) || hourly.NextGroup == nil ||
				hourly.NextGroup.Plans != 2 || hourly.NextGroup.EffectiveLimit != tc.limit ||
				hourly.EffectiveLimit != stricterScanLimit(tc.global, tc.hourly) {
				t.Fatalf("incorrect per-occurrence forecast: %+v group=%+v", view, hourly.NextGroup)
			}
			if f.scans != 0 || !bytes.Equal(before, callSnapshot(t, e)) ||
				e.ScheduleBoard().Schedules[1].Revision != hourly.Revision {
				t.Fatal("forecast mutated tasks or the persisted minute claim")
			}
			e.executeSchedule(t.Context(), id, hourly.Next)
			target := tc.limit
			if target == 0 {
				target = 9
			}
			if f.scans != 1 || e.db.Schedules[1].LastAdded != target || e.db.Schedules[0].LastStatus != "coalesced" {
				t.Fatal("forecast disagrees with actual scan", e.db.Schedules)
			}
		})
	}
}

func TestScheduleNextGroupDuringScan(t *testing.T) {
	e, _ := liveHarness(t)
	addCappedSchedule(t, e, "0 * * * *", 8)
	addCappedSchedule(t, e, "*/5 * * * *", 1)
	end := now().UTC().Truncate(time.Hour).Add(3 * time.Hour)
	e.db.Schedules[0].Updated = end.Add(-4 * time.Minute)
	e.db.Schedules[1].LastMinute = end.Add(-5 * time.Minute)
	e.db.Schedules[1].LastStatus = "running"
	e.db.Schedules[1].cancel = func() {}
	// Current execution state is not a permanent exemption at a future
	// occurrence. The two rows must agree on the same projected minute.
	for _, row := range e.ScheduleBoard().Schedules {
		if !row.Next.Equal(end) || row.NextGroup == nil || row.NextGroup.Plans != 2 || row.NextGroup.EffectiveLimit != 1 {
			t.Fatal("inconsistent projection while previous scan is active", row)
		}
	}
	// At admission an actual outstanding claim still excludes the peer.
	if e.db.Schedules[1].cancel == nil || e.claimMatchingSchedules(e.db.Schedules[0], end) != 8 ||
		e.db.Schedules[1].LastStatus != "running" {
		t.Fatal("projection disturbed the running scan")
	}
}

func TestScheduleNextGroupAfterClockRollback(t *testing.T) {
	e, recorder := liveHarness(t)
	f := &limitedIssues{recorder: recorder}
	e.forge = f
	at := now().UTC().Truncate(time.Hour).Add(2 * time.Hour)
	addCappedSchedule(t, e, "0 * * * *", 1)
	tick(e, t.Context(), at)
	if f.scans != 1 || e.db.Schedules[0].LastAdded != 1 {
		t.Fatal("missing original minute claim")
	}
	// After a clock correction two newly added plans fall on an already
	// consumed minute. Neither will read the repository at that time.
	addCappedSchedule(t, e, "*/5 * * * *", 4)
	addCappedSchedule(t, e, "*/10 * * * *", 2)
	for i := 1; i <= 2; i++ {
		e.db.Schedules[i].Updated = at.Add(-time.Minute)
	}
	view := e.ScheduleBoard().Schedules
	if !view[1].Next.Equal(at.Add(5*time.Minute)) || view[1].NextGroup != nil ||
		!view[2].Next.Equal(at.Add(10*time.Minute)) || view[2].NextGroup == nil ||
		view[2].NextGroup.Plans != 2 || view[2].NextGroup.EffectiveLimit != 2 {
		t.Errorf("forecast includes a consumed minute: %v %v", view[1].Next, view[2].Next)
	}
	tick(e, t.Context(), at)
	if f.scans != 1 || e.db.Schedules[1].LastStatus != "coalesced" || e.db.Schedules[2].LastStatus != "coalesced" {
		t.Fatal("consumed minute was replayed")
	}
	tick(e, t.Context(), at.Add(5*time.Minute))
	tick(e, t.Context(), at.Add(10*time.Minute))
	if f.scans != 3 || e.db.Schedules[1].LastAdded != 2 || e.db.Schedules[2].LastStatus != "coalesced" {
		t.Fatal("subsequent minute did not follow the forecast")
	}
}

func TestScheduleDisableBeforeAdmission(t *testing.T) {
	e, _ := liveHarness(t)
	id := testSchedule(t, e, "issue", "* * * * *")
	plan, child, ok := e.claimSchedule(t.Context(), id, scheduleMinute())
	if !ok {
		t.Fatal("minute not claimed")
	}
	defer plan.cancel()
	x := candidate{repo: plan.Repo, source: plan.Source, key: "32", title: "test admission"}
	if child.Err() != nil {
		t.Fatal("scan already cancelled")
	}
	// A candidate passed the loop's cancellation check, but disable
	// acquired the state lock first and persisted the stop request.
	if _, err := e.UpdateSchedule(ScheduleCommand{Action: "disable", ID: id}); err != nil {
		t.Fatal(err)
	}
	before := callSnapshot(t, e)
	if err := e.enqueueContext(child, x, &plan); err != context.Canceled || e.db.Today != 1 ||
		len(e.db.Tasks) != 1 || !bytes.Equal(before, callSnapshot(t, e)) {
		t.Fatal("disabled scan consumed quota or changed the task queue", err)
	}
	if err := e.Create(plan.Repo, "manual task", ""); err != nil || e.db.Today != 2 {
		t.Fatal("cancellation leaked into unrelated intake", err)
	}
}

func TestScheduleNextGroupEligibility(t *testing.T) {
	e, _ := liveHarness(t)
	addCappedSchedule(t, e, "0 * * * *", 6)
	addCappedSchedule(t, e, "*/5 * * * *", 4)
	addCappedSchedule(t, e, "* * * * *", 2)
	from := now().UTC().Truncate(time.Hour).Add(time.Hour)
	for i := range e.db.Schedules {
		e.db.Schedules[i].Updated = from
	}
	original := e.db.Schedules[2]
	view := e.ScheduleBoard().Schedules[0]
	if view.NextGroup == nil || view.NextGroup.Plans != 3 || view.NextGroup.EffectiveLimit != 2 {
		t.Fatal("missed third plan", view.NextGroup)
	}
	for _, exclude := range []func(*Schedule){
		func(s *Schedule) { s.Enabled = false },
		func(s *Schedule) { s.Base = "another-branch" },
		func(s *Schedule) { s.Source = "ci" },
		func(s *Schedule) { s.Repo = "different/repo" },
		func(s *Schedule) { s.Cron = "1 * * * *" },
		func(s *Schedule) { s.Updated = view.Next },
		func(s *Schedule) { s.LastMinute = view.Next.Add(time.Minute) },
	} {
		s := original
		exclude(&s)
		e.db.Schedules[2] = s
		group := e.ScheduleBoard().Schedules[0].NextGroup
		if group == nil || group.Plans != 2 || group.EffectiveLimit != 4 {
			t.Fatalf("ineligible plan changed projected limit: %+v %+v", s, group)
		}
	}
	e.db.Paused = true
	for _, plan := range e.ScheduleBoard().Schedules {
		if !plan.Next.IsZero() || plan.NextGroup != nil {
			t.Fatal("paused board shows pending scan group")
		}
	}
}

func TestScheduleLimitCoalescedAndDurable(t *testing.T) {
	for _, caps := range [][2]int{{1, 4}, {4, 1}, {0, 1}, {1, 0}} {
		e, recorder := liveHarness(t)
		f := &limitedIssues{recorder: recorder}
		e.forge = f
		at := scheduleMinute()
		leader := addCappedSchedule(t, e, "* * * * *", caps[0])
		other := addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), caps[1])
		e.executeSchedule(t.Context(), leader, at)
		plans := e.ScheduleBoard().Schedules
		if plans[0].LastAdded != 1 || plans[1].LastStatus != "coalesced" || !plans[1].LastMinute.Equal(at) ||
			len(e.db.Tasks) != 2 || f.scans != 1 {
			t.Fatal("failed to atomically claim all overlapping plans", plans)
		}
		if _, err := e.UpdateSchedule(ScheduleCommand{Action: "remove", ID: leader}); err != nil {
			t.Fatal(err)
		}
		e.executeSchedule(t.Context(), other, at)
		if f.scans != 1 || len(e.db.Tasks) != 2 {
			t.Fatal("leader removal freed consumed minute")
		}
		x, fx := bootCallSnapshot(t, e, callSnapshot(t, e))
		g := &limitedIssues{recorder: fx}
		x.forge = g
		tick(x, t.Context(), at)
		if g.scans != 0 || x.db.Schedules[0].LastStatus != "coalesced" {
			t.Fatal("removed leader made duplicate dispatch possible on restart")
		}
	}
}

func TestScheduleLimitManualScanAndUnrelatedPlans(t *testing.T) {
	e, recorder := liveHarness(t)
	f := &limitedIssues{recorder: recorder}
	e.forge = f
	at := scheduleMinute()
	addCappedSchedule(t, e, "* * * * *", 2)
	addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", (at.Minute()+1)%60), 1)
	disabled := addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), 1)
	if _, err := e.UpdateSchedule(ScheduleCommand{ID: disabled, Action: "disable"}); err != nil {
		t.Fatal(err)
	}
	tick(e, t.Context(), at)
	if f.scans != 1 || len(e.db.Tasks) != 3 {
		t.Fatal("an inactive schedule changed the cap")
	}
	if n, err := e.ScanRepository(t.Context(), "issue", "demo/checkout"); err != nil || n != 7 || f.scans != 2 {
		t.Fatal("manual scan inherited plan-specific cap", n, err)
	}
}

func TestScheduleLimitEditSafety(t *testing.T) {
	e, f := liveHarness(t)
	e.forge = &limitedIssues{recorder: f}
	id := addCappedSchedule(t, e, "* * * * *", 5)
	edit := ScheduleCommand{Action: "limit", ID: id, MaxNewTasks: scheduleLimit{1, true}, ConfirmLive: true}
	edit.Revision = e.ScheduleBoard().Schedules[0].Revision
	applyPolicy(t, e, `{"workflow":{"scan_limit":3}}`)
	if _, err := e.UpdateSchedule(edit); err == nil {
		t.Fatal("accepted stale global limit")
	}
	at := scheduleMinute()
	tick(e, t.Context(), at)
	v := e.ScheduleBoard().Schedules[0]
	edit.Revision = v.Revision
	if _, err := e.UpdateSchedule(edit); err != nil {
		t.Fatal(err)
	}
	after := e.ScheduleBoard().Schedules[0]
	if after.LastAdded != 3 || after.EffectiveLimit != 1 || after.Revision == v.Revision ||
		after.MaxNewTasks.value != 1 || !after.LastMinute.Equal(at) {
		t.Fatal("history changed or edit not applied", after)
	}
	callSnapshot(t, e)
	tick(e, t.Context(), at)
	tick(e, t.Context(), at.Add(time.Minute))
	if len(e.db.Tasks) != 5 || e.db.Schedules[0].LastAdded != 1 {
		t.Fatal("new cap not applied at next minute")
	}
	addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Add(2*time.Minute).Minute()), 2)
	s, _, ok := e.claimSchedule(t.Context(), id, at.Add(2*time.Minute))
	if !ok || s.runLimit != 1 {
		t.Fatal("claim lost effective cap")
	}
	defer s.cancel()
	edit.Revision = e.ScheduleBoard().Schedules[0].Revision
	edit.MaxNewTasks = scheduleLimit{4, true}
	if _, err := e.UpdateSchedule(edit); err == nil {
		t.Fatal("changed running schedule")
	}
	// Edits to a coalesced peer apply to future runs only.
	peer := e.ScheduleBoard().Schedules[1]
	edit.ID, edit.Revision = peer.ID, peer.Revision
	if _, err := e.UpdateSchedule(edit); err != nil || s.runLimit != 1 {
		t.Fatal("concurrent edit changed the active cap", err)
	}
}

func TestScheduleLimitRollbackOnStorageError(t *testing.T) {
	for _, edit := range []bool{false, true} {
		e, f := liveHarness(t)
		repo := &limitedIssues{recorder: f}
		e.forge = repo
		at := scheduleMinute()
		id := addCappedSchedule(t, e, "* * * * *", 3)
		addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), 1)
		before := digest(e.db.Schedules)
		e.path = filepath.Join(t.TempDir(), "absent", "live.json")
		if edit {
			req := ScheduleCommand{Action: "limit", ID: id, Revision: e.ScheduleBoard().Schedules[0].Revision, MaxNewTasks: scheduleLimit{2, true}, ConfirmLive: true}
			if _, err := e.UpdateSchedule(req); err == nil {
				t.Fatal("did not surface edit failure")
			}
		} else {
			tick(e, t.Context(), at)
		}
		if digest(e.db.Schedules) != before || e.fault == nil || !e.db.Paused || repo.scans != 0 || e.db.Schedules[0].cancel != nil {
			t.Fatal("failed edit or group claim leaked into memory")
		}
	}
}

func TestScheduleLimitUpgradeV9(t *testing.T) {
	e := offline(t)
	testSchedule(t, e, "todo", "* * * * *")
	e.db.Schema = 9
	raw, err := json.Marshal(e.db)
	if err != nil || bytes.Contains(raw, []byte("max_new_tasks")) || CheckState("demo", bytes.NewReader(raw)) != nil {
		t.Fatal("invalid legacy sample", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if backup, err := os.ReadFile(e.path + ".v9.bak"); err != nil || !bytes.Equal(raw, backup) ||
		x.db.Schema != 10 || x.db.Schedules[0].MaxNewTasks.set {
		t.Fatal("legacy data changed or missing", err)
	}
	for _, limit := range []string{"null", "true", "-1", "1.5", "0", "10001", "1", "10000"} {
		for _, schema := range []int{9, 10} {
			input := strings.Replace(string(raw), `"schema_version":9`, fmt.Sprintf(`"schema_version":%d`, schema), 1)
			input = strings.Replace(input, `"schedules":[{`, `"schedules":[{"max_new_tasks":`+limit+",", 1)
			want := schema == 10 && (limit == "0" || limit == "1" || limit == "10000")
			if (CheckState("demo", strings.NewReader(input)) == nil) != want {
				t.Fatal("unexpected admission", schema, limit)
			}
		}
	}
}

func TestScheduleGlobalLimitStrictValidation(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"workflow":{"scan_limit":3}}`)
	applyPolicy(t, e, `{"workflow":{"scan_limit":4}}`)
	rev := e.revision()
	raw := callSnapshot(t, e)
	path := filepath.Join(t.TempDir(), "sample.json")
	for _, bad := range []string{"null", "true", "0.0", "10001", "-1", `"1"`, "1e-1000", "{}"} {
		data := `{"workflow":{"scan_limit":` + bad + `}}`
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil {
			t.Fatal("deployment limit accepted", bad)
		}
		req := policyPatch(t, e, data)
		if _, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: rev, Repo: "demo/checkout", Source: "issue", Values: req.Values}); err == nil {
			t.Fatal("invalid preview", bad)
		}
		if e.UpdateSettings(req) == nil || e.revision() != rev || e.cfg.Workflow.ScanLimit != 4 {
			t.Fatal("invalid live limit", bad)
		}
		for _, original := range []string{"3", "4"} {
			damaged := bytes.Replace(raw, []byte(`"scan_limit":`+original), []byte(`"scan_limit":`+bad), 1)
			if bytes.Equal(damaged, raw) || CheckState("live", bytes.NewReader(damaged)) == nil {
				t.Fatal("unsafe stored limit", bad, original)
			}
		}
	}
	if err := e.UpdateSettings(SettingsPatch{Revision: rev, Rollback: e.Settings(true).Versions[0].ID}); err != nil || e.cfg.Workflow.ScanLimit != 3 {
		t.Fatal("valid rollback", err)
	}
	applyPolicy(t, e, `{"workflow":{"scan_limit":0}}`)
	if e.ScheduleBoard().ScanLimit != 0 {
		t.Fatal("zero limit did not clear the cap")
	}
}
