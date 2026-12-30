package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// Migration fixtures built by a current worker must reproduce the fields
// present before settings-at-claim evidence was introduced.
func omitClaimSettings(s *State) {
	for _, records := range s.History {
		for i := range records {
			records[i].SettingsAtClaim = attemptSettings{}
		}
	}
}

func attemptSnapshots(t *testing.T, e *Engine, id string, want ...AttemptSettingsSnapshot) []AttemptView {
	t.Helper()
	stored := digest(e.db)
	rows, ok := e.AttemptViewsFor(id, AdminEntry())
	if !ok || len(rows) != len(want) || stored != digest(e.db) {
		t.Fatal("history read changed storage or lost rows")
	}
	for i, row := range rows {
		if row.SettingsAtClaim != (attemptSettings{}) {
			t.Fatal("private reference in embedded attempt")
		}
		got := row.SettingsSnapshot
		if want[i].State == "" {
			if got != nil {
				t.Fatal("unexpected settings version", i)
			}
		} else if got == nil || *got != want[i] {
			t.Fatalf("row %d got %+v want %+v", i, got, want[i])
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil || bytes.Contains(raw, []byte("settings_at_claim")) || bytes.Contains(raw, []byte("revision")) {
		t.Fatal("private revision in serialized history")
	}
	return rows
}

func TestAttemptSettingsClaimAndReplay(t *testing.T) {
	e, _ := liveHarness(t)
	original := e.revision()
	sub, job := callJob(t, e)
	id := job.ID
	disk := callSnapshot(t, e)
	if got := readCallState(t, disk).History[id][0].SettingsAtClaim; got.Version != 0 || got.Revision != original {
		t.Fatal("initial version not checkpointed with the running attempt")
	}
	if err := CheckAttemptSettings("live", bytes.NewReader(disk)); err != nil {
		t.Fatal(err)
	}
	rows := attemptSnapshots(t, e, id, AttemptSettingsSnapshot{0, "current"})
	b, _ := json.Marshal(rows[0].SettingsSnapshot)
	if string(b) != `{"version":0,"state":"current"}` {
		t.Fatal("version zero dropped or private fields exposed")
	}
	applyPolicy(t, e, `{"require_approval":true,"model_routes":[{"source":"issue","main":{"model":"new-writer"}}]}`)
	next := e.revision()
	e.work(t.Context(), sub, job)
	first := attemptSnapshots(t, e, id, AttemptSettingsSnapshot{0, "retained"})[0]
	if first.Status != "awaiting_approval" || len(first.AgentCalls) != 2 || first.AgentCalls[0].Model != "test" {
		t.Fatal("configuration changed during a claimed job")
	}
	x, forge := bootCallSnapshot(t, e, callSnapshot(t, e))
	task := x.find(id)
	attemptSnapshots(t, x, id, AttemptSettingsSnapshot{0, "retained"})
	if x.Decide(id, task.ApprovalID, "reject", "one more pass") != nil || x.Action(id, "retry") != nil || !x.step(t.Context()) {
		t.Fatal("retry")
	}
	rows = attemptSnapshots(t, x, id, AttemptSettingsSnapshot{1, "current"}, AttemptSettingsSnapshot{0, "retained"})
	if rows[0].Status != "awaiting_approval" || rows[0].AgentCalls[0].Model != "new-writer" ||
		x.db.History[id][1].SettingsAtClaim.Revision != next {
		t.Fatal("route selection diverged from the claim settings")
	}
	if err := x.UpdateSettings(SettingsPatch{Revision: next, Rollback: original}); err != nil {
		t.Fatal(err)
	}
	// Rolling back identical values creates a new settings revision.
	paid := task.Cost
	if x.Decide(id, task.ApprovalID, "approve", "") != nil || !x.step(t.Context()) {
		t.Fatal("approval replay")
	}
	rows = attemptSnapshots(t, x, id, AttemptSettingsSnapshot{}, AttemptSettingsSnapshot{1, "retained"}, AttemptSettingsSnapshot{0, "retained"})
	if !rows[0].Replay || rows[0].Calls != 0 || task.Cost != paid || len(forge.requested) != 1 || len(forge.publications) != 1 ||
		x.db.History[id][2].SettingsAtClaim != (attemptSettings{}) {
		t.Fatal("publication replay attributed a new generation")
	}
	callSnapshot(t, x)
}

func TestAttemptSettingsRepeatedNumberAndReview(t *testing.T) {
	e, _ := liveHarness(t)
	parent, stop := context.WithCancel(t.Context())
	sub, job, ok := e.claim(parent)
	stop()
	if !ok {
		t.Fatal("no initial claim")
	}
	e.work(parent, sub, job)
	applyPolicy(t, e, `{"workers":3}`)
	if !e.step(t.Context()) {
		t.Fatal("interrupted claim did not resume")
	}
	rows := attemptSnapshots(t, e, job.ID, AttemptSettingsSnapshot{1, "current"}, AttemptSettingsSnapshot{0, "retained"})
	if rows[0].Attempt != rows[1].Attempt || rows[1].Status != "interrupted" || rows[1].Calls != 0 {
		t.Fatal("expected reused attempt number")
	}
	x, _, m := failedReview(t)
	applyPolicy(t, x, `{"workers":3}`)
	enqueueReview(t, x)
	m.unavailable = false
	if !x.step(t.Context()) {
		t.Fatal("missing one-shot review")
	}
	rows = attemptSnapshots(t, x, x.db.Tasks[0].ID, AttemptSettingsSnapshot{2, "current"}, AttemptSettingsSnapshot{1, "retained"})
	if rows[0].ReviewSource != 1 || rows[0].Calls != 2 || rows[0].AgentCalls[0].Stage != "review" {
		t.Fatal("review-only claim did not get its own settings")
	}
}

func TestAttemptSettingsAvailability(t *testing.T) {
	e, _ := liveHarness(t)
	id := e.db.Tasks[0].ID
	e.step(t.Context())
	// The base can change without incrementing version zero.
	raw := callSnapshot(t, e)
	e.defaults.Daily++
	drift, _ := bootCallSnapshot(t, e, raw)
	attemptSnapshots(t, drift, id, AttemptSettingsSnapshot{0, "unavailable"})
	e.defaults.Daily--
	applyPolicy(t, e, `{"workers":3}`)
	h := &e.db.Settings.History[0]
	h.Values = fields{"workers": json.RawMessage("4")}
	if _, err := e.PreviewVersion(h.ID); err == nil {
		t.Fatal("expected unpreviewable history")
	}
	attemptSnapshots(t, e, id, AttemptSettingsSnapshot{0, "unavailable"})
	h.Values = nil
	attemptSnapshots(t, e, id, AttemptSettingsSnapshot{0, "retained"})
	for i := 4; i <= 23; i++ {
		applyPolicy(t, e, fmt.Sprintf(`{"workers":%d}`, i))
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	attemptSnapshots(t, x, id, AttemptSettingsSnapshot{0, "unavailable"})
}

func TestAttemptSettingsVisibility(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	e.step(t.Context())
	id := task.ID
	for _, actor := range []AccessEntry{
		{Role: "viewer", Scope: "all"},
		{Role: "operator", Scope: "all"},
		{Role: "approver", Scope: "all"},
		{ID: "root", Role: "admin", Scope: "selected", Repositories: []string{task.Repo}},
		{ID: "unknown", Role: "admin", Scope: "all"},
	} {
		rows, ok := e.AttemptViewsFor(id, actor)
		if !ok || len(rows) != 1 || rows[0].SettingsSnapshot != nil || rows[0].SettingsAtClaim != (attemptSettings{}) {
			t.Fatal("settings exposed outside deployment administrator scope", actor.Role)
		}
	}
	if _, ok := e.AttemptViewsFor(id, AccessEntry{Role: "viewer", Scope: "selected", Repositories: []string{"other/repo"}}); ok {
		t.Fatal("read out-of-scope attempt")
	}
	legacy, _ := e.AttemptViews(id)
	history, _ := e.AttemptHistory(id)
	detail, _ := e.TaskDetail(AdminEntry(), id, "")
	state, _ := e.View()
	for _, v := range []any{legacy, history, json.RawMessage(detail.Body), json.RawMessage(state)} {
		raw, err := json.Marshal(v)
		if err != nil || bytes.Contains(raw, []byte("settings_at_claim")) || bytes.Contains(raw, []byte("settings_snapshot")) ||
			bytes.Contains(raw, []byte(e.revision())) {
			t.Fatal("private claim metadata escaped history projection")
		}
	}
	record := &e.db.History[id][0]
	record.Hidden = true
	attemptSnapshots(t, e, id, AttemptSettingsSnapshot{})
	record.Hidden = false
	record.Diff = "api_key: sample-only"
	if !attemptSnapshots(t, e, id, AttemptSettingsSnapshot{})[0].Hidden {
		t.Fatal("sensitive history not hidden")
	}
	e.cfg.Repos[0].Paths = []string{"other/"}
	attemptSnapshots(t, e, id)
}

func TestAttemptSettingsStorage(t *testing.T) {
	e, _ := liveHarness(t)
	sub, job := callJob(t, e)
	raw := callSnapshot(t, e)
	e.work(t.Context(), sub, job)
	s := readCallState(t, raw)
	ref, _ := json.Marshal(s.History[job.ID][0].SettingsAtClaim)
	binding := `"revision":"` + e.revision() + `"`
	for _, bad := range []string{
		"null", `{}`, `{"version":0}`, `{` + binding + `}`, `{"version":null,` + binding + `}`,
		`{"version":-1,` + binding + `}`, `{"version":1,` + binding + `}`,
		`{"version":0,"version":1,` + binding + `}`, `{"Version":0,` + binding + `}`,
		`{"version":0,"revision":null}`, `{"version":0,"revision":"` + strings.Repeat("A", 64) + `"}`,
		`{"version":0,"revision":"short"}`, `{"version":0,"extra":1,` + binding + `}`,
	} {
		input := bytes.Replace(raw, ref, []byte(bad), 1)
		if CheckState("live", bytes.NewReader(input)) == nil || CheckAttemptSettings("live", bytes.NewReader(input)) == nil {
			t.Fatal("malformed claim evidence accepted")
		}
	}
	for _, mutate := range []func(*State){
		func(s *State) { s.Mode = "demo" },
		func(s *State) { s.Schema = 9 },
		func(s *State) { s.Settings = nil },
		func(s *State) { s.History[job.ID][0].Simulated = true },
		func(s *State) { s.History[job.ID][0].Replay = true },
	} {
		x := readCallState(t, raw)
		mutate(&x)
		if CheckState(x.Mode, bytes.NewReader(encodeCallState(t, x))) == nil {
			t.Fatal("claim metadata allowed outside live dispatch")
		}
	}
	omitClaimSettings(&s)
	old := encodeCallState(t, s)
	if CheckState("live", bytes.NewReader(old)) != nil || CheckAttemptSettings("live", bytes.NewReader(old)) == nil ||
		CheckAttemptSettings("demo", bytes.NewReader(raw)) == nil {
		t.Fatal("old snapshot or mode accepted as evidence")
	}
	x, _ := bootCallSnapshot(t, e, old)
	attemptSnapshots(t, x, job.ID, AttemptSettingsSnapshot{})
	demo := offline(t)
	if demo.Create("demo/checkout", "offline task", "") != nil || !demo.step(t.Context()) {
		t.Fatal("demo dispatch")
	}
	attemptSnapshots(t, demo, demo.db.Tasks[0].ID, AttemptSettingsSnapshot{})
	if bytes.Contains(encodeCallState(t, demo.db), []byte("settings_at_claim")) {
		t.Fatal("recorded simulated settings")
	}
}

func TestAttemptSettingsNullGuards(t *testing.T) {
	const claim = `"settings_at_claim":{"version":0,"revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},`
	const task = `{"id":%q,"repo":"demo/checkout","base":"main","branch":"forgepilot/test","status":"failed","attempt":1,"max_attempts":1}`
	const row = `{%s"attempt":1,"status":"failed","started_at":"2026-01-01T00:00:00Z","finished_at":"2026-01-01T00:00:01Z"}`
	// Different tasks may both have a row at index 0. A legacy null in one
	// must not invalidate a sibling's otherwise unambiguous evidence.
	for _, tc := range []struct {
		name, version, first, second string
		valid                        bool
	}{
		{"no-claim", `"version":null`, `"replay":null,`, `"simulated":null,`, true},
		{"legacy-sibling", `"version":0`, claim, `"simulated":null,"replay":null,`, true},
		{"false", `"version":0`, claim + `"simulated":false,"replay":false,`, "", true},
		{"omitted-version", "", claim, "", true},
		{"null-version", `"version":null`, claim, "", false},
		{"null-replay", `"version":0`, claim + `"replay":null,`, "", false},
		{"null-simulated", `"version":0`, "", `"simulat\u0065d":null,` + claim, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"mode":"live","schema_version":10,"settings":{%s},"tasks":[%s,%s],"history":{"a":[%s],"b":[%s]}}`,
				tc.version, fmt.Sprintf(task, "a"), fmt.Sprintf(task, "b"), fmt.Sprintf(row, tc.first), fmt.Sprintf(row, tc.second))
			state := CheckState("live", strings.NewReader(raw))
			probe := CheckAttemptSettings("live", strings.NewReader(raw))
			if (state == nil) != tc.valid || (probe == nil) != (tc.valid && strings.Contains(raw, "settings_at_claim")) {
				t.Fatalf("unexpected snapshot validation: state=%v capability=%v", state, probe)
			}
		})
	}
}

func TestAttemptSettingsVersionOverflow(t *testing.T) {
	for _, mode := range []string{"online", "deployment"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			e.db.Settings.Version = math.MaxUint64 - 1
			applyPolicy(t, e, `{"workers":3}`)
			if !e.step(t.Context()) || e.db.Settings.Version != math.MaxUint64 {
				t.Fatal("last representable settings version should remain usable")
			}
			before := callSnapshot(t, e)
			if mode == "online" {
				if _, err := e.ApplySettings(policyPatch(t, e, `{"workers":3}`)); err != nil {
					t.Fatal("no-op settings change", err)
				}
				change := policyPatch(t, e, `{"workers":4}`)
				_, previewErr := e.PreviewSettingsImpact(change)
				_, writeErr := e.ApplySettings(change)
				if previewErr == nil || writeErr == nil || e.cfg.Workers != 3 || e.db.Settings.Version != math.MaxUint64 {
					t.Fatal("settings change allowed version wraparound")
				}
			} else {
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				cfg := e.defaults
				cfg.Daily++
				if x, err := Open(cfg, f, f, e.test); err == nil {
					x.Close()
					t.Fatal("deployment drift wrapped the settings version")
				}
			}
			if after, err := os.ReadFile(e.path); err != nil || !bytes.Equal(before, after) {
				t.Fatal("last readable volume changed", err)
			}
		})
	}
}
