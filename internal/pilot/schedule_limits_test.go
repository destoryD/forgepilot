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
