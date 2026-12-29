package pilot

import (
	"bytes"
	"encoding/json"
	"forgepilot/internal/agent"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineStateCheck(t *testing.T) {
	for _, raw := range []string{`{}`, `{"mode":"live"}`, `{"mode":"demo"}{}`, `{"mode":"demo","schema_version":12}`, `{"mode":"demo","tasks":[null]}`} {
		if CheckState("demo", strings.NewReader(raw)) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if err := CheckState("live", strings.NewReader(`{"mode":"live","schema_version":1,"tasks":[]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestStateUpgradeAndRecovery(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"workers":4}`)
	if err := e.Create("demo/checkout", "legacy", ""); err != nil {
		t.Fatal(err)
	}
	cfg, path := e.defaults, e.path
	e.db.Schema = 0
	raw, _ := json.Marshal(e.db)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		x, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if x.db.Schema != stateSchema || x.cfg.Workers != 4 || x.db.Tasks[0].Title != "legacy" {
			t.Fatal("lost migrated records")
		}
		x.Close()
		saved, err := os.ReadFile(path + ".v0.bak")
		if err != nil || !bytes.Equal(saved, raw) {
			t.Fatal("lost original bytes", err)
		}
	}
	for _, bad := range []string{`{"mode":"demo","schema_version":99}`, `{"mode":"demo","today_tasks":-1}`, `{"mode":"demo","pending":{"abc":{}}}`, `{"mode":"demo","tasks":[null]}`, `{"mode":"demo","tasks":[]}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if x, err := Open(cfg, nil, nil, nil); err == nil {
			x.Close()
			t.Fatalf("accepted newer, invalid or conflicting backup %s", bad)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != bad {
			t.Fatal("rewrote invalid state")
		}
	}
}

func TestUpgradeV3RetainsPlanningReceipt(t *testing.T) {
	dir := t.TempDir()
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, dir, f)
	req := planningRequest(t, e)
	plan, err := e.DecomposeGoal(t.Context(), req)
	if err != nil || plan.Estimated || plan.Cost <= 0 {
		t.Fatal(plan, err)
	}
	path := e.path
	e.db.Schema = 3
	raw, err := json.MarshalIndent(e.db, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		restored := openPlanning(t, dir, f)
		got, err := restored.DecomposeGoal(t.Context(), req)
		if err != nil || !got.Replayed || got.Cost != plan.Cost || len(got.Steps) != 2 ||
			restored.db.Schema != stateSchema || len(restored.db.Inflight) != 0 || f.requests.Load() != 1 {
			t.Fatal("migration lost or reissued the original request", got, err)
		}
		if err := restored.Close(); err != nil {
			t.Fatal(err)
		}
		if saved, err := os.ReadFile(path + ".v3.bak"); err != nil || !bytes.Equal(saved, raw) {
			t.Fatal("missing original v3 bytes", err)
		}
	}
}

func TestUpgradeV1KeepsUniqueBackups(t *testing.T) {
	e := offline(t)
	if err := e.Create("demo/checkout", "v1 queue", ""); err != nil {
		t.Fatal(err)
	}
	cfg, file := e.defaults, e.path
	e.db.Schema = 1
	raw, err := json.Marshal(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file+".v0.bak", []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		x, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if x.db.Schema != stateSchema || len(x.db.Tasks) != 1 || x.db.Tasks[0].Title != "v1 queue" {
			t.Fatal("v1 task lost")
		}
		if err = x.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for suffix, want := range map[string][]byte{".v0.bak": []byte("retained"), ".v1.bak": raw} {
		b, err := os.ReadFile(file + suffix)
		if err != nil || !bytes.Equal(b, want) {
			t.Fatal("damaged source backup", suffix, err)
		}
	}
	if err = os.WriteFile(file, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if x, err := Open(cfg, nil, nil, nil); err == nil {
		x.Close()
		t.Fatal("accepted conflicting v1 backup")
	}
}

func TestCallSurvivesInterruptedAttempt(t *testing.T) {
	e, f := liveHarness(t)
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("no job")
	}
	req := agent.Task{Files: map[string]string{"src/y": "old"}}
	if _, err := e.draft(sub, job, e.cfg.route(false), &req); err != nil {
		t.Fatal(err)
	}
	if e.reserved <= 0 || e.reserved >= job.reservation {
		t.Fatal("reservation did not shrink")
	}
	e.active[job.ID]()
	e.Close() // crash before test/review and work() settlement
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	got := x.db.Tasks[0]
	if len(got.Calls) != 1 || got.Calls[0].Time.IsZero() || got.Cost != 0.0001 || x.db.Spent != got.Cost || got.Status != "queued" {
		t.Fatal("missing call after restart", got)
	}
	if !x.step(t.Context()) || len(got.Calls) != 3 || got.Cost != 0.00025 || x.db.Spent != got.Cost || x.reserved != 0 {
		t.Fatal("incorrect final settlement", got)
	}
}

func TestMutationStorageFault(t *testing.T) {
	e := offline(t)
	e.path = filepath.Join(t.TempDir(), "missing", "demo.json")
	if e.Create("demo/checkout", "fault", "") == nil || len(e.db.Tasks) != 0 || e.db.Today != 0 || !e.db.Paused {
		t.Fatal("phantom task")
	}
	for _, decision := range []string{"approve", "reject"} {
		e, f := liveHarness(t)
		applyPolicy(t, e, `{"require_approval":true}`)
		e.step(t.Context())
		job := e.db.Tasks[0]
		e.path = filepath.Join(t.TempDir(), "missing", "state.json")
		if e.Decide(job.ID, job.ApprovalID, decision, "why") == nil || job.ApprovalID == "" || job.Status != "awaiting_approval" || len(e.db.Pending) != 1 || len(f.publications) > 0 {
			t.Fatal("lost pending approval")
		}
	}
}
