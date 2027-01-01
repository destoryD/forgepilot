package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScheduleCountsCLI(t *testing.T) {
	const probe = "-check-schedule-counts live"
	const sample = `{"schema_version":10,"mode":"live","paused":true,"tasks":[],
		"schedules":[{"id":"1234567890abcdef","repo":"demo/checkout","base":"main","source":"issue",
		"cron":"* * * * *","enabled":true,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z",
		"last_minute":"2026-01-01T00:01:00Z","last_status":"running","last_added":0,"last_added_known":true}]}`
	t.Setenv("FORGEPILOT_TOKEN", "conflicting-input")
	t.Setenv("FORGEPILOT_TOKEN_FILE", "no-such-file")
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "snapshot")
	stdin, args := os.Stdin, os.Args
	defer func() { os.Stdin, os.Args = stdin, args }()
	check := func(input, flags string, want bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		os.Stdin, os.Args = f, append([]string{"forgepilot"}, strings.Fields(flags)...)
		if err := run(); (err == nil) != want {
			t.Fatalf("flags=%q want valid=%t, err=%v, input=%s", flags, want, err, input)
		}
		if !want && input == sample {
			if n, err := f.Seek(0, io.SeekCurrent); err != nil || n != 0 {
				t.Fatalf("invalid flags %q consumed stdin", flags)
			}
		}
	}
	check(sample, probe, true)
	demo := strings.NewReplacer(`"live"`, `"demo"`, `"issue"`, `"todo"`, "running", "interrupted", `"last_added":0`, `"last_added":1`).Replace(sample)
	check(demo, "--check-schedule-counts=demo", true)
	check(demo, probe, false)
	// A restore envelope must preserve and validate the original schema.
	review := `"restore_source_schema":10,"restore_review":{"id":"` + strings.Repeat("2", 32) +
		`","source_sha256":"` + strings.Repeat("a", 64) + `","restored_at":"2026-01-02T00:00:00Z",
		"webhooks":0,"interrupted_calls":0,"spent_usd":0},`
	wrapped := strings.Replace(sample, "{", "{"+review, 1)
	check(wrapped, probe, true)
	check(strings.Replace(wrapped, `"restore_source_schema":10`, `"restore_source_schema":9`, 1), probe, false)
	check(strings.Replace(wrapped, `"paused":true`, `"paused":false`, 1), probe, false)
	// Old snapshots remain readable, but do not prove support for the marker.
	old := strings.Replace(sample, `,"last_added_known":true`, "", 1)
	check(old, "-check-state live", true)
	check(old, probe, false)
	for _, tc := range [][2]string{
		{`"schema_version":10`, `"schema_version":9`}, {`"running"`, `"ok"`},
		{`"last_added_known":true`, `"last_added_known":false`}, {`"last_added_known":true`, `"last_added_known":null`},
		{`"last_added":0,`, ""}, {`"last_added":0`, `"last_added":null`}, {`"last_added":0`, `"last_added":-1`},
		{`"tasks":[]`, `"tasks":[null]`},
	} {
		check(strings.Replace(sample, tc[0], tc[1], 1), probe, false)
	}
	check(sample+"{}", probe, false)
	for _, flags := range []string{
		"-check-schedule-counts", "--check-schedule-counts=", "-check-schedule-counts invalid",
		probe + " " + probe, probe + " extra", "extra " + probe, "-- " + probe,
		probe + " -doctor", probe + " -check", "-check-state live " + probe,
		probe + " -check-plan-rejections live", "-check-token-archive live " + probe,
		probe + " -data ignored", probe + " -version", "-h " + probe, probe + " -help",
	} {
		check(sample, flags, false)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
		t.Fatal("schedule probe touched the working directory", err)
	}
}
