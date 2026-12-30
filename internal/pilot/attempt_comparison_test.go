package pilot

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"
)

// nil means the wire field must be absent. An empty, non-nil slice is a
// successful comparison with a retained version that has the same values.
func checkAttemptComparison(t *testing.T, row AttemptView, current uint64, want []string) {
	t.Helper()
	raw, err := json.Marshal(row)
	var card map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &card) != nil {
		t.Fatal("cannot read attempt card")
	}
	got := row.SettingsComparison
	value, present := card["settings_comparison"]
	if want == nil {
		if got != nil || present {
			t.Fatal("comparison must be omitted")
		}
		return
	}
	if got == nil || got.CurrentVersion != current || got.ChangedFields == nil || !slices.Equal(got.ChangedFields, want) {
		t.Fatalf("comparison = %+v, want current version %d and keys %v", got, current, want)
	}
	var fields map[string]json.RawMessage
	keys, _ := json.Marshal(want)
	if json.Unmarshal(value, &fields) != nil || len(fields) != 2 ||
		string(fields["current_version"]) != strconv.FormatUint(current, 10) || string(fields["changed_fields"]) != string(keys) {
		t.Fatal("comparison must contain only the current version and sorted field names")
	}
}

func TestAttemptComparisonMatchesPreview(t *testing.T) {
	e, f := liveHarness(t)
	task := e.db.Tasks[0]
	original := e.revision()
	f.reject = true
	if !e.step(t.Context()) || task.Status != "queued" {
		t.Fatal("expected one retry")
	}
	task.Next, f.reject = time.Time{}, false
	if !e.step(t.Context()) || task.Status != "pr_open" {
		t.Fatal("missing second attempt")
	}
	current := AttemptSettingsSnapshot{0, "current"}
	for _, row := range attemptSnapshots(t, e, task.ID, current, current) {
		checkAttemptComparison(t, row, 0, nil)
	}
	// Include a policy absent from the target version and a setting not used
	// by the task, so the field list represents the full settings comparison.
	applyPolicy(t, e, `{"workers":3,"agents":{"reviewer":{"prompt":"private audit guidance"}},"scan_minutes":15}`)
	preview, err := e.PreviewVersion(original)
	want := slices.Sorted(maps.Keys(preview.Changes))
	if err != nil || !slices.Equal(want, []string{"agents", "scan_minutes", "workers"}) {
		t.Fatal("unexpected rollback preview", want, err)
	}
	retained := AttemptSettingsSnapshot{0, "retained"}
	rows := attemptSnapshots(t, e, task.ID, retained, retained)
	checkAttemptComparison(t, rows[0], 1, want)
	rows[0].SettingsComparison.ChangedFields[0] = "modified"
	rows[0].SettingsComparison.CurrentVersion = 99
	checkAttemptComparison(t, rows[1], 1, want)
	checkAttemptComparison(t, attemptSnapshots(t, e, task.ID, retained, retained)[0], 1, want)

	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	for _, row := range attemptSnapshots(t, x, task.ID, retained, retained) {
		checkAttemptComparison(t, row, 1, want)
	}
	if err := x.UpdateSettings(SettingsPatch{Revision: x.revision(), Rollback: original}); err != nil {
		t.Fatal(err)
	}
	if preview, err := x.PreviewVersion(original); err != nil || len(preview.Changes) != 0 {
		t.Fatal("rollback did not restore original settings", err)
	}
	for _, row := range attemptSnapshots(t, x, task.ID, retained, retained) {
		checkAttemptComparison(t, row, 2, []string{})
	}
}

func TestAttemptComparisonVisibility(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	if !e.step(t.Context()) {
		t.Fatal("missing dispatch")
	}
	applyPolicy(t, e, `{"workers":3}`)
	checkAttemptComparison(t, attemptSnapshots(t, e, task.ID, AttemptSettingsSnapshot{0, "retained"})[0], 1, []string{"workers"})
	for _, actor := range []AccessEntry{
		{Role: "operator", Scope: "all"},
		{ID: "root", Role: "admin", Scope: "selected", Repositories: []string{task.Repo}},
		{ID: "unknown", Role: "admin", Scope: "all"},
	} {
		rows, ok := e.AttemptViewsFor(task.ID, actor)
		if !ok || len(rows) != 1 {
			t.Fatal("missing public attempt")
		}
		checkAttemptComparison(t, rows[0], 1, nil)
	}
	record := &e.db.History[task.ID][0]
	record.Hidden = true
	checkAttemptComparison(t, attemptSnapshots(t, e, task.ID, AttemptSettingsSnapshot{})[0], 1, nil)
	record.Hidden = false
	// A matching history ID cannot authorize a comparison when the original
	// values no longer pass the rollback preview's integrity check.
	e.db.Settings.History[0].Values = fields{"workers": json.RawMessage("4")}
	if _, err := e.PreviewVersion(record.SettingsAtClaim.Revision); err == nil {
		t.Fatal("invalid saved version still previewable")
	}
	checkAttemptComparison(t, attemptSnapshots(t, e, task.ID, AttemptSettingsSnapshot{0, "unavailable"})[0], 1, nil)
}
