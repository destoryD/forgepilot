package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAttemptSettingsCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prior, args })
	const claim = `"settings_at_claim":{"version":0,"revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},`
	const raw = `{"mode":"live","paused":true,"schema_version":10,"settings":{"version":0},
		"tasks":[{"id":"abc","repo":"sample/offline","base":"main","branch":"forgepilot/abc",
			"status":"failed","attempt":2,"max_attempts":2}],
		"history":{"abc":[{` + claim + `"attempt":2,"status":"failed",
			"started_at":"2026-01-01T00:00:00Z","finished_at":"2026-01-01T00:00:01Z"}]}}`
	file := filepath.Join(t.TempDir(), "snapshot")
	for _, tc := range []struct {
		input, mode string
		extra       []string
		ok          bool
	}{
		{raw, "live", nil, true},
		{strings.Replace(raw, claim, "", 1), "live", nil, false},
		{strings.Replace(raw, "aaaa", "XXXX", 1), "live", nil, false},
		{strings.Replace(raw, "live", "demo", 1), "live", nil, false},
		{raw, "demo", nil, false},
		{raw, "", nil, false},
		{raw, "live", []string{"-check-attempt-settings", "live"}, false},
		{raw, "live", []string{"-check-state", "live"}, false},
		{raw, "live", []string{"-check-review-decisions", "live"}, false},
		{raw, "live", []string{"-doctor"}, false},
		{raw, "live", []string{"-check"}, false},
		{raw, "live", []string{"extra"}, false},
	} {
		if err := os.WriteFile(file, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-attempt-settings", tc.mode}, tc.extra...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("dispatch settings CLI mode %q, args %v: %v", tc.mode, tc.extra, result)
		}
	}
}
