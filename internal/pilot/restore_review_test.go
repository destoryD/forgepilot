package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func restoreMarker() RestoreReview {
	return RestoreReview{ID: strings.Repeat("1c", 16), Source: strings.Repeat("ab", 32), RestoredAt: "2026-06-14T03:04:05Z", Spent: 0.0315}
}

func checkedReview(id string) RestoreConfirmation {
	return RestoreConfirmation{ID: id, GitHub: true, Billing: true, Queue: true}
}

func TestRestoreReviewGuardAcrossUpgradeAndRestart(t *testing.T) {
	e, f, job := queuedCorrection(t)
	e.EnableWebhooks()
	sendSignal(t, e, webhook(1, "issue"))
	if _, ok := e.claimWebhook(t.Context()); !ok {
		t.Fatal("missing running webhook")
	}
	sendSignal(t, e, webhook(2, "issue"))
	job.ManualRepair = true
	e.db.Schema = 7
	omitClaimSettings(&e.db)
	e.db.Bindings = nil // 1.17 had no persistent numeric bindings
	e.db.RestoreSource = restoreSchema(6 + 1)
	e.db.Paused = true
	marker := restoreMarker()
	marker.Webhooks = 2
	e.db.RestoreReview = marker
	raw := encodeCallState(t, e.db)
	if CheckRestoreReview("live", bytes.NewReader(raw)) != nil || os.WriteFile(e.path, raw, 0600) != nil {
		t.Fatal("invalid fixture")
	}
	x := reopenPublication(t, e, f, f)
	backup, err := os.ReadFile(e.path + ".restore-" + marker.ID + ".v6.bak")
	if err != nil || !bytes.Equal(backup, raw) || x.db.Schema != stateSchema {
		t.Fatal("restore migration backup", err)
	}
	if bytes.Contains(callSnapshot(t, x), []byte("restore_source_schema")) {
		t.Fatal("old schema envelope survived initial migration")
	}
	countLogs := len(x.find(job.ID).Logs)
	y := reopenPublication(t, x, f, f)
	y.EnableWebhooks()
	ctx := t.Context()
	info := y.RestoreStatus()
	if !info.Required || info.Webhooks != 2 || info.ID == marker.ID || info.Source != marker.Source || info.Queued != 1 || info.Spent != marker.Spent || info.ID != x.RestoreStatus().ID {
		t.Fatalf("review changed on restart: %+v", info)
	}
	task := y.find(job.ID)
	if !task.Paused || task.ManualRepair || len(task.Logs) != countLogs {
		t.Fatal("stale manual authorization or repeated log")
	}
	if len(y.db.Webhooks) != 2 || y.db.Webhooks[0].active() || y.db.Webhooks[1].active() {
		t.Fatal("old signals eligible")
	}
	if _, ok := y.claimWebhook(ctx); ok {
		t.Fatal("unexpected webhook claim")
	}
	if y.step(ctx) || !y.paused() {
		t.Fatal("scheduled during review")
	}
	_, scan := y.Scan(ctx, "issue")
	_, plan := y.DecomposeGoal(ctx, PlanRequest{})
	_, preview := y.PreviewPlan(PlanInput{})
	for name, err := range map[string]error{
		"pause": y.Pause(false), "sync": y.SyncPRs(ctx, task.ID), "decide": y.Decide(task.ID, "", "approve", ""),
		"batch": y.Batch([]string{task.ID}, "retry"), "resume": y.Action(task.ID, "resume"),
		"webhook": y.AcceptWebhook(webhook(3, "issue")), "scan": scan, "plan": plan, "preview": preview,
	} {
		if !errors.Is(err, ErrRestoreRequired) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, view := range []string{"full", "summary", "report"} {
		v, err := y.StateView(AdminEntry(), view, "")
		if err != nil || view != "report" && !bytes.Contains(v.Body, []byte(`"restore_required":true`)) {
			t.Fatal("missing review indicator", view, err)
		}
		for _, s := range []string{"restore_review", info.ID, marker.Source, marker.ID} {
			if bytes.Contains(v.Body, []byte(s)) {
				t.Fatal("exposed private review", view, s)
			}
		}
	}
	for i := range 3 {
		input := checkedReview(info.ID)
		switch i {
		case 0:
			input.GitHub = false
		case 1:
			input.Billing = false
		case 2:
			input.Queue = false
		}
		if y.ConfirmRestore(input) == nil {
			t.Fatal("unchecked acknowledgement", i)
		}
	}
	if y.Create(task.Repo, "New local item", "") != nil || y.ConfirmRestore(checkedReview(info.ID)) == nil || !y.db.needsReview() {
		t.Fatal("stale review survived queue mutation")
	}
	fresh := y.RestoreStatus()
	if fresh.Queued != 2 || fresh.ID == info.ID {
		t.Fatal("no new queue generation")
	}
	if err := y.ConfirmRestore(checkedReview(fresh.ID)); err != nil {
		t.Fatal(err)
	}
	if !y.paused() || y.RestoreStatus().Required || y.step(ctx) || y.ConfirmRestore(checkedReview(fresh.ID)) == nil {
		t.Fatal("review repeated or resumed")
	}
	z := reopenPublication(t, y, f, f)
	z.EnableWebhooks()
	_, audit := z.AccessList()
	if !z.paused() || z.RestoreStatus().Required || len(audit) == 0 || audit[0].Actor != "root" || audit[0].Action != "restore.confirm" ||
		z.Pause(false) != nil || !z.find(job.ID).Paused || len(f.requested) != 1 || len(f.publications) != 1 {
		t.Fatal("review/authorization persisted incorrectly")
	}
	if _, ok := z.claimWebhook(ctx); ok {
		t.Fatal("old delivery replay")
	}
	sendSignal(t, z, webhook(3, "issue"))
	if _, ok := z.claimWebhook(ctx); !ok {
		t.Fatal("new delivery unavailable")
	}
}

func TestRestoreReviewApprovalAndPublication(t *testing.T) {
	for _, approved := range []bool{false, true} {
		e, f := liveHarness(t)
		applyPolicy(t, e, `{"require_approval":true}`)
		if !e.step(t.Context()) {
			t.Fatal("no task")
		}
		task := e.db.Tasks[0]
		id, approval := task.ID, task.ApprovalID
		if approved {
			if err := e.Decide(id, approval, "approve", ""); err != nil {
				t.Fatal(err)
			}
		} else {
			task.ApprovalID = strings.Repeat("f", 64)
		} // rotated by the offline restore
		e.db.Paused, e.db.RestoreReview = true, restoreMarker()
		if err := e.save(); err != nil {
			t.Fatal(err)
		}
		x := reopenPublication(t, e, f, f)
		info := x.RestoreStatus()
		if x.Decide(id, x.find(id).ApprovalID, "approve", "") != ErrRestoreRequired || !x.paused() || x.step(t.Context()) {
			t.Fatal("unsafe approval")
		}
		if err := x.ConfirmRestore(checkedReview(info.ID)); err != nil {
			t.Fatal(err)
		}
		if approved {
			if info.Approvals != 0 || info.Publications != 1 || info.Queued != 1 || !x.find(id).Paused || x.Pause(false) != nil || x.step(t.Context()) ||
				x.Action(id, "resume") != nil {
				t.Fatal("publication not separately held")
			}
		} else {
			if info.Approvals != 1 || info.Publications != 0 || x.Decide(id, approval, "approve", "") == nil ||
				x.Decide(id, x.find(id).ApprovalID, "approve", "") != nil || x.Pause(false) != nil {
				t.Fatal("approval authorization not bound to restored ID")
			}
		}
		if !x.step(t.Context()) || x.find(id).Status != "pr_open" || len(f.publications) != 1 || len(f.requested) != 1 {
			t.Fatal("unexpected post-review publication")
		}
	}
}

func TestRestoreReviewInterruptedCall(t *testing.T) {
	e, _ := liveHarness(t)
	db := readCallState(t, snapshotWriter(t, e))
	db.Paused, db.RestoreReview = true, restoreMarker()
	db.RestoreReview.Interrupted = 1
	raw := encodeCallState(t, db)
	cost := db.Inflight[0].Estimate
	for range 2 {
		x, f := bootCallSnapshot(t, e, raw)
		job := x.db.Tasks[0]
		if len(job.Calls) != 1 || !job.Calls[0].Estimated || x.RestoreStatus().Interrupted != 1 || x.db.Spent != cost ||
			x.Action(job.ID, "retry") != ErrRestoreRequired || x.step(t.Context()) || len(f.requested) != 0 {
			t.Fatal("interrupted call repeated or not settled")
		}
		raw = callSnapshot(t, x)
	}
}

func TestRestoreReviewHoldAlreadyPaidStage(t *testing.T) {
	e, _ := liveHarness(t)
	var snapshot []byte
	test := e.test
	e.test = func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
		snapshot = callSnapshot(t, e)
		return test(ctx, image, cmd, files)
	}
	if !e.step(t.Context()) || len(snapshot) == 0 {
		t.Fatal("missing test-stage snapshot")
	}
	e.test = test
	db := readCallState(t, snapshot)
	task := db.Tasks[0]
	if len(db.Inflight) != 0 || task.Status != "testing" || task.Cost <= 0 {
		t.Fatal("expected a settled writer before testing")
	}
	db.Paused, db.RestoreReview = true, restoreMarker()
	db.RestoreReview.Spent = db.Spent
	x, f := bootCallSnapshot(t, e, encodeCallState(t, db))
	if !x.find(task.ID).Paused || x.ConfirmRestore(checkedReview(x.RestoreStatus().ID)) != nil || x.Pause(false) != nil || x.step(t.Context()) ||
		len(f.requested) > 0 || x.find(task.ID).Cost != task.Cost {
		t.Fatal("repeated a settled call after global resume")
	}
	if x.Action(task.ID, "resume") != nil || !x.step(t.Context()) || len(f.requested) != 1 {
		t.Fatal("operator cannot resume held work")
	}
}

func TestRestoreReviewAtomicCommit(t *testing.T) {
	for _, fault := range []bool{true, false} {
		e, _ := liveHarness(t)
		e.db.RestoreReview, e.db.Paused = restoreMarker(), true
		if err := e.save(); err != nil {
			t.Fatal(err)
		}
		original := e.path
		if fault {
			e.path = filepath.Join(t.TempDir(), "missing", "live.json")
		}
		input := checkedReview(e.RestoreStatus().ID)
		var group sync.WaitGroup
		accepted := make(chan bool, 8)
		for range 8 {
			group.Add(1)
			go func() {
				defer group.Done()
				if e.ConfirmRestore(input) == nil {
					accepted <- true
				}
			}()
		}
		group.Wait()
		raw, err := os.ReadFile(original)
		if err != nil {
			t.Fatal(err)
		}
		disk := readCallState(t, raw)
		_, events := e.AccessList()
		count := 0
		for _, event := range events {
			if event.Action == "restore.confirm" {
				count++
			}
		}
		if count != len(accepted) || fault && (count != 0 || e.fault == nil) || !fault && count != 1 || !e.paused() || !disk.Paused || e.RestoreStatus().Required != fault || disk.needsReview() != fault {
			t.Fatalf("atomic review count=%d fault=%v", count, fault)
		}
	}
}

func TestRestoreReviewOfflineGuard(t *testing.T) {
	marker := restoreMarker()
	obj, _ := json.Marshal(marker)
	envelope := `{"mode":"live","schema_version":7,"paused":true,"restore_review":` + string(obj) + `}`
	valid := func(s string) bool { return CheckRestoreReview("live", strings.NewReader(s)) == nil }
	if !valid(envelope) || valid(`{"mode":"live","paused":true}`) || CheckRestoreReview("demo", strings.NewReader(strings.Replace(envelope, "live", "demo", 1))) == nil {
		t.Fatal("unexpected probe result")
	}
	wrap := func(v string) string {
		return strings.Replace(envelope, `"paused":`, `"restore_source_schema":`+v+`,"paused":`, 1)
	}
	for _, v := range []string{"0", "5", "6", "7"} {
		if !valid(wrap(v)) {
			t.Fatal("rejected", v)
		}
	}
	for _, v := range []string{"-1", "null", "8", "0.0", `"0"`} {
		if valid(wrap(v)) {
			t.Fatal("accepted invalid source", v)
		}
	}
	if valid(strings.Replace(wrap("5"), `"schema_version":7`, `"schema_version":6`, 1)) || CheckState("live", strings.NewReader(`{"restore_source_schema":5,"schema_version":7,"mode":"live","paused":true}`)) == nil {
		t.Fatal("missing review or invalid wrapper")
	}
	for _, bad := range [][2]string{
		{`"schema_version":7`, `"schema_version":6`},
		{"true", "false"}, {string(obj), "null"}, {string(obj), "{}"}, {marker.ID, strings.ToUpper(marker.ID)}, {marker.Source, "0"},
		{"restore_review", "Restore_review"}, {`"id":`, `"id":null,"id":`}, {`"webhooks":0`, `"other":0`}, {`"webhooks":0,`, ""},
		{marker.RestoredAt, "2026-02-29T00:00:00Z"}, {marker.RestoredAt, "2026-01-01T01:02:03.1Z"}, {marker.RestoredAt, "0000-02-01T01:02:03Z"},
		{`"webhooks":0`, `"webhooks":null`}, {`"interrupted_calls":0`, `"interrupted_calls":-1`}, {"0.0315", "-1.0"},
	} {
		broken := strings.Replace(envelope, bad[0], bad[1], 1)
		if broken == envelope || valid(broken) || CheckState("live", strings.NewReader(broken)) == nil {
			t.Errorf("accepted %s", broken)
		}
	}
}
