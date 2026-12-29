package pilot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRollbackAndPreview(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"workers":4,"require_approval":true,"agents":{"main":{"model":"first"}}}`)
	first := e.Settings(true).Revision
	applyPolicy(t, e, `{"workers":7,"require_approval":false,"agents":{"main":{"model":"second"}}}`)
	latest := e.Settings(true)
	preview, err := e.PreviewVersion(first)
	if err != nil || preview.Revision != latest.Revision || len(preview.Changes) != 3 || string(preview.Changes["workers"]) != "4" || latest.Versions[0].ID != first {
		t.Fatal(err, preview)
	}
	public, _ := e.View()
	if strings.Contains(string(public), "first") {
		t.Fatal("state leaked settings history")
	}
	for _, bad := range []SettingsPatch{{Revision: first, Rollback: first}, {Revision: latest.Revision, Rollback: first, Reset: true}, {Revision: latest.Revision, Rollback: "unknown"}, {Revision: latest.Revision, Rollback: first, Values: fields{"workers": json.RawMessage("8")}}} {
		if e.UpdateSettings(bad) == nil {
			t.Fatal("accepted invalid rollback")
		}
	}
	e.Close()
	cfg := e.defaults
	cfg.Listen = "127.0.0.1:8181"
	x, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if err := x.UpdateSettings(SettingsPatch{Revision: x.Settings(true).Revision, Rollback: first}); err != nil {
		t.Fatal(err)
	}
	if x.cfg.Workers != 4 || !x.cfg.Approval || x.cfg.Team.Main.Model != "first" || x.Settings(true).Revision == first {
		t.Fatal("bad rollback")
	}
	if x.Settings(true).Versions[0].ID != latest.Revision {
		t.Fatal("cannot undo rollback")
	}
	if _, err = x.Scan(t.Context(), "todo"); err != nil {
		t.Fatal(err)
	}
	x.delay = 0
	if !x.step(t.Context()) || x.db.Tasks[0].Status != "awaiting_approval" || x.db.Tasks[0].Calls[0].Model != "first" {
		t.Fatal("rollback did not change runtime")
	}
	x.Close()
	y, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer y.Close()
	if y.cfg.Workers != 4 || !y.cfg.Approval {
		t.Fatal("rollback not durable")
	}
	y.Close()
	cfg.Daily++
	z, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.Settings(true).Versions) != 0 || !z.db.Paused {
		t.Fatal("retained stale history")
	}
}

func TestHistoryLimit(t *testing.T) {
	e := offline(t)
	original := e.Settings(true).Revision
	for i := 3; i < 25; i++ {
		applyPolicy(t, e, fmt.Sprintf(`{"workers":%d}`, i))
	}
	if len(e.Settings(true).Versions) != 20 {
		t.Fatal("history cap")
	}
	if _, err := e.PreviewVersion(original); err == nil {
		t.Fatal("expired version")
	}
	e.db.Settings.History[0].Values["workers"] = json.RawMessage("2")
	if _, err := e.PreviewVersion(e.db.Settings.History[0].ID); err == nil {
		t.Fatal("accepted changed historical configuration")
	}
}
