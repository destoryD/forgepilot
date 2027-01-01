package pilot

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestAdviceSourcesInvalid(t *testing.T) {
	e, _ := liveHarness(t)
	initial := e.revision()
	reject := func(raw string) {
		t.Helper()
		draft := `{"agents":` + raw + "}"
		if checkStoredRoles(json.RawMessage(raw), 10) == nil {
			t.Fatal("accepted invalid history", raw)
		}
		if _, err := e.PreviewWorkflow(workflowInput(t, e, "", draft)); err == nil {
			t.Fatal("accepted invalid preview", raw)
		}
		if e.UpdateSettings(policyPatch(t, e, draft)) == nil || initial != e.revision() {
			t.Fatal("invalid advice changed settings", raw)
		}
	}
	for _, value := range []string{`null`, `{}`, `"A"`, `false`, `[null]`, `[1]`, `[""]`, `[" A"]`, `["A","A"]`,
		`["A\nB"]`, `["` + strings.Repeat("A", 65) + `"]`, `["A","B","C","D","E","F","G","H"]`,
		`["规划"]`, `["主 Agent"]`, `["审查"]`, `["a"]`, `["Unknown"]`, `["B"]`} {
		reject(`{"specialists":[{"name":"A","stage":"plan","enabled":true},{"name":"B","stage":"review","enabled":true,"advice_from":` + value + `}]}`)
	}
	for _, item := range []string{
		`{"name":"A","stage":"review","enabled":true}`,
		`{"name":"A","stage":"plan","enabled":false}`,
		`{"name":"A","stage":"plan","enabled":true,"sources":["issue"]}`,
		`{"name":"A","stage":"plan","enabled":true,"when":"repair"}`,
	} {
		reject(`{"specialists":[` + item + `,{"name":"B","stage":"review","enabled":true,"advice_from":["A"]}]}`)
	}
	reject(`{"specialists":[{"name":"A","stage":"plan","advice_from":["A"]}]}`)
	reject(`{"specialists":[{"name":"B","stage":"plan","advice_from":["A"]},{"name":"A","stage":"plan"}]}`)
	reject(`{"planner":{"enabled":true},"specialists":[{"name":"A","stage":"plan","enabled":true},{"name":"B","stage":"plan","enabled":true,"parallel":true,"depends_on":["A"],"advice_from":["规划"]}]}`)
	for _, field := range []string{"main", "reviewer", "repair", "planner"} {
		if e.UpdateSettings(policyPatch(t, e, `{"agents":{"`+field+`":{"advice_from":[]}}}`)) == nil {
			t.Fatal("custom option accepted on", field)
		}
	}
}

func TestAdviceSourcesStoredPlacement(t *testing.T) {
	// Both current and dormant settings go through the same typed scanner.
	for _, form := range []string{`{"settings":{"values":%s}}`, `{"settings":{"history":[{"values":%s}]}}`} {
		accept := func(values string) bool {
			raw := strings.Replace(form, "%s", values, 1)
			return decodeStoredState([]byte(raw), new(State))
		}
		for _, values := range []string{
			`{"agents":{"main":{"advice_from":[]}}}`,
			`{"agents":{"planner":{"Advice_From":[]}}}`,
			`{"agents":{"reviewer":{"fallback":{"advice_from":[]}}}}`,
			`{"agents":{"specialists":[{"fallback":{"advice_from":[]}}]}}`,
			`{"model_routes":[{"main":{"advice_from":[]}}]}`,
		} {
			if accept(values) {
				t.Fatal("misplaced selection accepted", values)
			}
		}
		for _, values := range []string{
			`{"agents":{"main":{"extension":{"advice_from":[]}}}}`,
			`{"agents":{"specialists":[{"name":"A","stage":"plan","advice_from":[]}]}}`,
		} {
			if !accept(values) {
				t.Fatal("unexpected restriction on stored fields", values)
			}
		}
	}
}

func TestAdviceSourcesPreviewAndQueue(t *testing.T) {
	e, _ := liveHarness(t)
	const draft = `{"agents":{"planner":{"enabled":true},"specialists":[
		{"name":"QA","stage":"review","enabled":true,"advice_from":["B","A"],"sources":["issue"],"when":"first"},
		{"name":"A","stage":"plan","enabled":true,"parallel":true,"sources":["issue","manual"],"when":"first"},
		{"name":"B","stage":"plan","enabled":true,"parallel":true,"depends_on":["规划"],"advice_from":["规划"]},
		{"name":"C","stage":"plan","enabled":true,"advice_from":[]},
		{"name":"D","stage":"review","enabled":true,"advice_from":[]},
		{"name":"E","stage":"review","enabled":false,"advice_from":["C"]}
	]}}`
	req := workflowInput(t, e, "", draft)
	result, err := e.PreviewWorkflow(req)
	if err != nil {
		t.Fatal(err)
	}
	inputs := func(attempt workflowAttempt, want map[string][]string) {
		t.Helper()
		got := map[string][]string{}
		for _, wave := range attempt.Waves {
			for _, r := range wave.Roles {
				got[r.Name] = r.AdviceFrom
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v want %#v", got, want)
		}
	}
	first := map[string][]string{"规划": {}, "A": {}, "B": {"规划"}, "C": {}, "主 Agent": {"规划", "A", "B", "C"},
		"审查": {"规划", "A", "B", "C"}, "QA": {"A", "B"}, "D": {}}
	inputs(result.First, first)
	inputs(result.Repair, map[string][]string{"规划": {}, "B": {"规划"}, "C": {}, "主 Agent": {"规划", "B", "C"}, "审查": {"规划", "B", "C"}, "D": {}})
	inputs(*result.ReviewFirst, map[string][]string{"审查": {}, "QA": {}, "D": {}})
	inputs(*result.ReviewRepair, map[string][]string{"审查": {}, "D": {}})
	applyPolicy(t, e, draft)
	plan := readDispatchPlan(t, requireQueueDetail(t, e, e.db.Tasks[0], "ready"))
	inputs(plan.workflowAttempt, first)
}

func TestAdviceSourcesPersistAndRollback(t *testing.T) {
	e := offline(t)
	const draft = `{"agents":{"specialists":[{"name":"A","stage":"plan","enabled":false,"advice_from":[]},{"name":"B","stage":"review","enabled":false,"advice_from":["A"]}]}}`
	applyPolicy(t, e, draft)
	original := e.revision()
	raw := teamJSON(t, e.cfg.team())
	if !bytes.Contains(raw, []byte(`"advice_from":[]`)) || checkStoredRoles(raw, 9) == nil || checkStoredRoles(raw, 10) != nil {
		t.Fatal("empty list or schema lost")
	}
	reload := func(e *Engine) *Engine {
		t.Helper()
		cfg, rev := e.defaults, e.revision()
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		x, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { x.Close() })
		if x.revision() != rev {
			t.Fatal("revision changed after restart")
		}
		return x
	}
	e = reload(e)
	if !bytes.Equal(teamJSON(t, e.cfg.team()), raw) {
		t.Fatal("restriction lost on disk")
	}
	applyPolicy(t, e, strings.Replace(draft, `,"advice_from":[]`, "", 1))
	if e.revision() == original || e.cfg.team().adviceFrom("A") != nil {
		t.Fatal("empty list conflated with omitted field")
	}
	e = reload(e)
	if err := e.UpdateSettings(SettingsPatch{Revision: e.revision(), Rollback: original}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(teamJSON(t, e.cfg.team()), raw) {
		t.Fatal("rollback widened advice")
	}
}
