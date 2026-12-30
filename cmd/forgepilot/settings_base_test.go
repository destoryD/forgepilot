package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestSettingsBaseCLI(t *testing.T) {
	const marker = "FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"
	const private = "private-settings-probe"
	dir := t.TempDir()
	t.Chdir(dir)
	state := filepath.Join(dir, private+"-state")
	missing := filepath.Join(dir, private+"-missing")
	// A read-only check must never resolve deployment secrets or contact a runner.
	t.Setenv("FORGEPILOT_TOKEN", private)
	t.Setenv("FORGEPILOT_TOKEN_FILE", missing)
	write := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, private+name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	marshal := func(c pilot.Config) []byte {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// Fingerprint format of snapshots saved before the probe existed.
	base := func(c pilot.Config) string {
		c.Listen, c.Data = "", ""
		return fmt.Sprintf("%x", sha256.Sum256(marshal(c)))
	}
	demo := write("demo.json", []byte(`{}`))
	defaults, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	demoBase := base(defaults)
	bad := write("invalid.json", []byte(`{"unknown":"`+private+`"}`))
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", state, "https://model.invalid/v1", private
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "fixture:1", Command: []string{"check"}}}
	live := write("live.json", marshal(cfg))
	liveBase := base(cfg)
	other := cfg.Repos[0]
	other.Name = "demo/other"
	cfg.Repos = append(cfg.Repos, other)
	oldBase := base(cfg)
	for _, tc := range []struct {
		name   string
		args   []string
		ok     bool
		output string
	}{
		{"ordinary-check", []string{"-check", "-config", live}, true, ""},
		{"defaults", []string{"-check", "-config", demo, "-settings-base", demoBase}, true, ""},
		{"same-policy", []string{"-check", "-config", live, "-settings-base", liveBase, "-listen", ":8081", "-data", missing, "-runner-socket", missing}, true, ""},
		{"removed-repo", []string{"-check", "-config", live, "-settings-base", oldBase}, true, marker},
		{"removed-repo-overrides", []string{"-check", "-config", live, "-settings-base", oldBase, "-listen", ":8081", "-data", missing, "-runner-socket", missing}, true, marker},
		{"no-check", []string{"-config", live, "-settings-base", oldBase}, false, ""},
		{"implicit-config", []string{"-check", "-settings-base", oldBase}, false, ""},
		{"empty-config", []string{"-check", "-config=", "-settings-base", oldBase}, false, ""},
		{"duplicate-config", []string{"-check", "-config", demo, "-config", live, "-settings-base", oldBase}, false, ""},
		{"bad-config", []string{"-check", "-config", bad, "-settings-base", oldBase}, false, ""},
		{"missing-config", []string{"-check", "-config", missing, "-settings-base", oldBase}, false, ""},
		{"bad-listen", []string{"-check", "-config", live, "-settings-base", oldBase, "-listen", private}, false, ""},
		{"demo-runner", []string{"-check", "-config", demo, "-settings-base", oldBase, "-runner-socket", missing}, false, ""},
		{"bad-base", []string{"-check", "-config", live, "-settings-base", private}, false, ""},
		{"non-hex", []string{"-check", "-config", live, "-settings-base", strings.Repeat("z", 64)}, false, ""},
		{"duplicate-base", []string{"-check", "-config", live, "-settings-base", liveBase, "-settings-base", oldBase}, false, ""},
		{"doctor", []string{"-check", "-config", live, "-settings-base", oldBase, "-doctor"}, false, ""},
		{"state", []string{"-check", "-config", live, "-settings-base", oldBase, "-check-state", "live"}, false, ""},
		{"positional", []string{"-check", "-config", live, "-settings-base", oldBase, private}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			console, err := os.CreateTemp(t.TempDir(), "console")
			if err != nil {
				t.Fatal(err)
			}
			argv, stdin, stdout, stderr := os.Args, os.Stdin, os.Stdout, os.Stderr
			defer func() { os.Args, os.Stdin, os.Stdout, os.Stderr = argv, stdin, stdout, stderr }()
			os.Args = append([]string{"forgepilot"}, tc.args...)
			os.Stdin, os.Stdout, os.Stderr = console, console, console
			result := run()
			if err := console.Close(); err != nil {
				t.Fatal(err)
			}
			out, err := os.ReadFile(console.Name())
			if err != nil || (result == nil) != tc.ok || string(out) != tc.output {
				t.Fatal("unexpected exit status or output from settings probe")
			}
			if result != nil && (strings.Contains(result.Error(), private) || strings.Contains(result.Error(), oldBase)) {
				t.Fatal("settings probe exposed private input")
			}
		})
	}
	for _, path := range []string{state, missing, defaults.Data} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("probe created a state directory")
		}
	}
}
