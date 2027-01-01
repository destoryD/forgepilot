package pilot

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDisabledReposEmptyPatchKeepsQueuedReview(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	before := digest(e.db)
	req := policyPatch(t, e, `{"disabled_repos":[]}`)
	previewImpact(t, e, req, 0)
	if _, err := e.ApplySettings(req); err != nil || digest(e.db) != before || e.revision() != req.Revision || !reviewQuote(t, e).Queued {
		t.Fatal("empty list changed settings or revoked consent", err)
	}
	if err := e.UpdateSettings(policyPatch(t, e, `{"disabled_repos":null}`)); err == nil {
		t.Fatal("null is not an online list value")
	}
}

func TestDisabledReposSaveAndRestart(t *testing.T) {
	for _, tc := range []struct {
		name                string
		disabled, overrides []string
	}{
		{"omitted", nil, []string{"workers"}},
		{"empty", []string{}, []string{"workers"}},
		{"clear-deployment", []string{"demo/checkout"}, []string{"disabled_repos", "workers"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ReadConfig("")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Data, cfg.Disabled = t.TempDir(), tc.disabled
			open := func() *Engine {
				t.Helper()
				e, err := Open(cfg, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { e.Close() })
				return e
			}
			e := open()
			base := e.revision()
			applyPolicy(t, e, `{"workers":3,"disabled_repos":[]}`)
			saved := e.Settings(false)
			if !slices.Equal(saved.Overrides, tc.overrides) || len(saved.Changes) != 1 ||
				strings.Contains(saved.Changes[0].Message, "仓库开关") != (len(tc.disabled) > 0) {
				t.Fatal("incorrect overrides or audit record", saved.Overrides, saved.Changes)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			x := open()
			if x.paused() || x.revision() != saved.Revision || x.cfg.Workers != 3 || len(x.cfg.Disabled) != 0 {
				t.Fatal("saved settings did not reconstruct their revision")
			}
			if err := x.UpdateSettings(SettingsPatch{Revision: saved.Revision, Rollback: base}); err != nil || !slices.Equal(x.cfg.Disabled, tc.disabled) {
				t.Fatal("rollback did not restore deployment defaults", err)
			}
			diff, err := x.PreviewVersion(saved.Revision)
			if err != nil || len(diff.Changes) != len(tc.overrides) || len(tc.disabled) > 0 && string(diff.Changes["disabled_repos"]) != "[]" {
				t.Fatal("clear must remain explicit only for disabled defaults", err)
			}
		})
	}
}

func TestDisabledReposLegacyRevision(t *testing.T) {
	e, _ := liveHarness(t)
	id, original := e.db.Tasks[0].ID, e.revision()
	if !e.step(t.Context()) {
		t.Fatal("dispatch")
	}
	// Older versions persisted [] on top of a nil deployment list, even
	// though both policies enabled every repository. Keep both original IDs.
	state := readCallState(t, callSnapshot(t, e))
	state.Settings.Version = 1
	state.Settings.Values = fields{"disabled_repos": json.RawMessage("[]")}
	state.Settings.History = []settingsVersion{{VersionInfo: VersionInfo{ID: original, Version: 0, Saved: now()}}}
	cfg := e.defaults
	cfg.Listen, cfg.Data, cfg.Disabled = "", "", []string{}
	legacy := digest([]any{1, cfg})
	x, _ := bootCallSnapshot(t, e, encodeCallState(t, state))
	if x.revision() != legacy || x.paused() {
		t.Fatal("upgrade changed the active revision")
	}
	preview, err := x.PreviewVersion(original)
	if err != nil || len(preview.Changes) != 0 {
		t.Fatal("equivalent repository lists appear in rollback preview", err)
	}
	retained := AttemptSettingsSnapshot{0, "retained"}
	checkAttemptComparison(t, attemptSnapshots(t, x, id, retained)[0], 1, []string{})
	if err := x.UpdateSettings(SettingsPatch{Revision: legacy, Rollback: original}); err != nil || x.revision() != legacy {
		t.Fatal("equivalent rollback rewrote the legacy revision", err)
	}
	applyPolicy(t, x, `{"workers":3}`)
	y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
	if y.revision() != x.revision() || !slices.Equal(y.Settings(false).Overrides, []string{"workers"}) {
		t.Fatal("new save kept a redundant override or lost its revision")
	}
	if err := y.UpdateSettings(SettingsPatch{Revision: y.revision(), Rollback: legacy}); err != nil {
		t.Fatal("historical empty-list revision cannot be restored", err)
	}
	z, _ := bootCallSnapshot(t, y, callSnapshot(t, y))
	if z.revision() != y.revision() || z.cfg.Workers != e.defaults.Workers {
		t.Fatal("rollback did not survive restart")
	}
	checkAttemptComparison(t, attemptSnapshots(t, z, id, retained)[0], 3, []string{})
}
