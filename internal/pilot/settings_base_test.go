package pilot

import (
	"slices"
	"strings"
	"testing"
)

func TestSettingsBaseMatchesStartupAfterRepositoryRemoval(t *testing.T) {
	e, f := liveHarness(t)
	cfg := e.defaults
	cfg.Data = t.TempDir()
	other := cfg.Repos[0]
	other.Name = "demo/other"
	cfg.Repos = append(slices.Clone(cfg.Repos), other)
	open := func() *Engine {
		t.Helper()
		x, err := Open(cfg, f, f, e.test)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	old := open()
	applyPolicy(t, old, `{"disabled_repos":["demo/other"]}`)
	base := old.db.Settings.Base
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Listen = "127.0.0.1:9090"
	moved := cfg
	moved.Data = "another-directory"
	if changed, err := moved.SettingsBaseChanged(base); err != nil || changed {
		t.Fatal("moving state and changing the listener must preserve overrides")
	}
	unchanged := open()
	if unchanged.paused() || !slices.Equal(unchanged.cfg.Disabled, []string{"demo/other"}) {
		t.Fatal("unchanged deployment did not apply the saved override")
	}
	if err := unchanged.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Repos = cfg.Repos[:1]
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := overlay(cfg, unchanged.db.Settings.Values); err == nil {
		t.Fatal("stale override should fail against the smaller deployment")
	}
	if changed, err := cfg.SettingsBaseChanged(base); err != nil || !changed {
		t.Fatal("repository removal did not signal deployment drift")
	}
	next := open()
	defer next.Close()
	p := next.db.Settings
	if !next.paused() || len(p.Values) != 0 || len(p.History) != 0 || len(next.cfg.Disabled) != 0 {
		t.Fatal("startup did not clear the stale override and pause")
	}
	if changed, err := cfg.SettingsBaseChanged(p.Base); err != nil || changed {
		t.Fatal("probe disagreed with the new stored fingerprint")
	}
}

func TestSettingsBaseRejectsUncertainInputs(t *testing.T) {
	c := Defaults()
	for _, base := range []string{"", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("A", 64), strings.Repeat("a", 63) + "\n", strings.Repeat("z", 64)} {
		if changed, err := c.SettingsBaseChanged(base); changed || err == nil {
			t.Error("invalid saved fingerprint was treated as evidence of a deployment change")
		}
	}
}
