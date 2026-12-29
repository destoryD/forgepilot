package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreReviewCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	defer func() { os.Stdin, os.Args = prior, args }()
	raw := `{"mode":"live","paused":true,"schema_version":7,"restore_source_schema":6,"restore_review":{"id":"` + strings.Repeat("2", 32) + `","source_sha256":"` + strings.Repeat("a", 64) + `","restored_at":"2026-11-06T09:00:12Z","webhooks":0,"interrupted_calls":0,"spent_usd":0}}`
	for _, tc := range []struct {
		input, mode string
		ok          bool
	}{
		{raw, "live", true}, {raw, "demo", false}, {strings.Replace(raw, "true", "false", 1), "live", false},
		{`{"mode":"live","paused":true,"schema_version":7}`, "live", false},
	} {
		file := filepath.Join(t.TempDir(), "probe")
		if err := os.WriteFile(file, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = r, []string{"forgepilot", "-check-restore-review", tc.mode}
		result := run()
		r.Close()
		if (result == nil) != tc.ok {
			t.Fatal("CLI review check", tc.mode, result)
		}
	}
}
