package pilot

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBudgetJSONRejectsSilentRemoval(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"daily_usd":1}}}`)
	applyPolicy(t, e, `{"agents":{"main":{"daily_usd":2}}}`)
	before := callSnapshot(t, e)
	revision := e.revision()
	path := filepath.Join(t.TempDir(), "config.json")
	for _, input := range []string{
		`{"daily_usd":null}`,
		`{"daily_usd":1e-999}`,
		`{"agents":{"main":{"daily_usd":null}}}`,
		`{"agents":{"reviewer":{"attempt_usd":null}}}`,
		`{"agents":{"planner":{"daily_usd":1e-900}}}`,
		`{"agents":{"repair":{"attempt_usd":-2E-324}}}`,
		`{"agents":{"specialists":[{"name":"QA","stage":"review","enabled":true,"daily_usd":0.01e-323}]}}`,
		`{"agents":{"specialists":[{"name":"QA","stage":"plan","enabled":false,"attempt_usd":1e-500}]}}`,
		`{"model_routes":[{"source":"issue","main":{"model":"extra"},"max_attempt_usd":null}]}`,
		`{"model_routes":[{"source":"issue","main":{"model":"extra"},"max_attempt_usd":1E-999}]}`,
		`{"input_per_million_usd":-1e-500}`,
		`{"output_per_million_usd":null}`,
		`{"agents":{"main":{"input_per_million_usd":1e-999}}}`,
		`{"agents":{"reviewer":{"output_per_million_usd":null}}}`,
		`{"agents":{"planner":{"enabled":true,"cache_read_per_million_usd":1e-999}}}`,
		`{"agents":{"repair":{"enabled":false,"cache_write_per_million_usd":-2e-324}}}`,
		`{"agents":{"main":{"fallback":{"model":"standby","output_per_million_usd":null}}}}`,
		`{"agents":{"specialists":[{"name":"QA","stage":"review","enabled":true,"fallback":{"model":"standby","cache_read_per_million_usd":1e-900}}]}}`,
		`{"model_routes":[{"source":"issue","main":{"model":"extra","cache_write_per_million_usd":1e-900}}]}`,
		`{"model_routes":[{"source":"issue","reviewer":{"model":"extra","input_per_million_usd":null}}]}`,
		`{"model_routes":[{"source":"issue","repo":null,"main":{"model":"extra"}}]}`,
		`{"model_routes":[{"source":null,"repo":"demo/checkout","main":{"model":"extra"}}]}`,
		`{"model_routes":[{"source":"ci","reviewer":null,"main":{"model":"extra"}}]}`,
		`{"model_routes":[{"source":"manual","main":null,"reviewer":{"model":"extra"}}]}`,
		`{"model_routes":[{"source":"issue","main":{"model":"extra","provider":null}}]}`,
		`{"agents":{"specialists":[{"name":"QA","stage":"review","enabled":true,"when":null}]}}`,
		`{"agents":{"specialists":[{"name":"QA","stage":"review","enabled":false,"provider":null}]}}`,
		`{"agents":{"reviewer":{"model":null}}}`,
		`{"agents":{"repair":{"enabled":true,"provider":null}}}`,
		`{"agents":{"main":{"fallback":{"model":"standby","provider":null}}}}`,
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil {
			t.Errorf("accepted deployment %s", input)
		}
		if _, err := e.PreviewWorkflow(workflowInput(t, e, "", input)); err == nil {
			t.Errorf("accepted preview %s", input)
		}
		if err := e.UpdateSettings(policyPatch(t, e, input)); err == nil {
			t.Errorf("accepted settings %s", input)
		}
		for _, history := range []bool{false, true} {
			db := readCallState(t, before)
			values := db.Settings.Values
			if history {
				values = db.Settings.History[0].Values
			}
			// Keep the original tokens inside settings' json.RawMessage.
			if err := json.Unmarshal([]byte(input), &values); err != nil {
				t.Fatal(err)
			}
			raw := encodeCallState(t, db)
			if CheckState("live", bytes.NewReader(raw)) == nil {
				t.Errorf("accepted snapshot (history=%v) %s", history, input)
			}
			cfg := e.defaults
			cfg.Data = t.TempDir()
			state := filepath.Join(cfg.Data, "live.json")
			if err := os.WriteFile(state, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if x, err := Open(cfg, e.forge, e.models, e.test); err == nil {
				x.Close()
				t.Fatalf("opened invalid snapshot (history=%v) %s", history, input)
			}
			if after, err := os.ReadFile(state); err != nil || !bytes.Equal(after, raw) {
				t.Fatal("failed restore altered saved state", err)
			}
		}
	}
	if e.revision() != revision || !bytes.Equal(callSnapshot(t, e), before) {
		t.Error("rejected settings changed the running policy or saved state")
	}
}

func TestBudgetJSONExplicitZeroAndLegacyRestore(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"daily_usd":1,"attempt_usd":1}}}`)
	const zeros = `{"agents":{"main":{"daily_usd":-0.00e-900,"attempt_usd":0E+14,"input_per_million_usd":0e-600},
		"planner":{"enabled":false,"daily_usd":5e-324,"fallback":{"model":"backup","provider":"","output_per_million_usd":0}},
		"specialists":[{"enabled":true,"stage":"review","name":"QA","when":"","daily_usd":0,"attempt_usd":0.00,"cache_read_per_million_usd":0}]},
		"model_routes":[{"source":"issue","main":{"model":"extra","provider":"","cache_write_per_million_usd":-0.0e-500},"max_attempt_usd":0e-500}]}`
	applyPolicy(t, e, zeros)
	// Preserve explicit zeros in the snapshot even when the current writer
	// would omit them. Old deployment and revision IDs must not change.
	db := readCallState(t, callSnapshot(t, e))
	if err := json.Unmarshal([]byte(zeros), &db.Settings.Values); err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, encodeCallState(t, db))
	team := x.cfg.team()
	if team.Main.DailyUSD != 0 || team.Main.AttemptUSD != 0 || team.Planner.DailyUSD == 0 ||
		len(team.Specialists) != 1 || !team.Specialists[0].Enabled || len(x.cfg.ModelRoutes) != 1 ||
		x.cfg.ModelRoutes[0].Main.Provider == nil || *x.cfg.ModelRoutes[0].Main.Provider != "" ||
		x.cfg.ModelRoutes[0].MaxAttemptUSD != 0 || x.revision() != e.revision() {
		t.Fatal("explicit zero or the smallest positive amount changed on restart")
	}
	rev := x.revision()
	applyPolicy(t, x, `{"agents":{},"model_routes":[]}`)
	y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
	if err := y.UpdateSettings(SettingsPatch{Revision: y.revision(), Rollback: rev}); err != nil || y.cfg.settingsBase() != e.cfg.settingsBase() {
		t.Fatal("explicit zeros changed the retained settings ID or policy", err)
	}
	legacy := []byte(`{"schema_version":4,"mode":"demo","settings":{"values":{"agents":{"reviewer":{"daily_usd":0,"temperature":null}}}},"extension":{"daily_usd":null,"attempt_usd":1e-500,"provider":null,"source":null,"when":null,"input_per_million_usd":1e-500}}`)
	if err := CheckState("demo", bytes.NewReader(legacy)); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetJSONDeploymentAndStrictSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	const start = `{"mode":"live","model_endpoint":"https://example.invalid/v1","model":"test","input_per_million_usd":1,"output_per_million_usd":1,
		"repositories":[{"name":"demo/checkout","base":"main","paths":["src/"],"test_image":"demo","test_command":["check"],"daily_usd":`
	for _, amount := range []string{"0", "0e-500", "2", "null", "1e-900", "-2E-324", `"1"`} {
		if err := os.WriteFile(path, []byte(start+amount+`}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := ReadConfig(path)
		want := amount == "0" || amount == "0e-500" || amount == "2"
		if (err == nil) != want {
			t.Errorf("repository daily_usd=%s, err=%v", amount, err)
		}
	}
	e, _ := liveHarness(t)
	for _, bad := range []string{
		`{"daily_usd":0}`,
		`{"repositories":[{"daily_usd":2}]}`,
		`{"agents":{"main":{"unknown":1}}}`,
		`{"agents":{"main":{"Daily_usd":1}}}`,
		`{"model_routes":[{"source":"issue","main":{"model":"x","unknown":1}}]}`,
	} {
		if e.UpdateSettings(policyPatch(t, e, bad)) == nil {
			t.Errorf("unexpected settings acceptance %s", bad)
		}
	}
}
