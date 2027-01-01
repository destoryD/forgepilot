package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenArchiveCLI(t *testing.T) {
	const header = `{"schema_version":10,"mode":"live","day":"2026-12-01","paused":true,"tasks":[]`
	const sample = header + `,"token_archive":{"rows":[{"day":"2026-12-01","repo":"demo/checkout",
		"kind":"task","calls":1,"missing":0,"estimated":0,"failed":0,"input":3,"output":2,
		"read":1,"write":0,"cost_usd":0.005}]}}`
	const probe = "-check-token-archive live"

	// No deployment credentials, state directory or service should be needed.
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
			t.Fatalf("flags=%q want valid=%t, err=%v", flags, want, err)
		}
		if !want && input == sample {
			if n, err := f.Seek(0, io.SeekCurrent); err != nil || n != 0 {
				t.Fatalf("invalid flags %q consumed stdin", flags)
			}
		}
		if after, err := os.ReadFile(path); err != nil || string(after) != input {
			t.Fatal("archive probe changed the input snapshot", err)
		}
	}
	check(sample, probe, true)
	check(sample, "--check-token-archive=live", true)
	// Old snapshots are valid state but cannot prove preservation of the archive.
	check(header+"}", "-check-state live", true)
	for _, input := range []string{
		header + "}",
		header + `,"token_archive":null}`,
		header + `,"token_archive":{"rows":[]}}`,
		strings.Replace(sample, `"live"`, `"demo"`, 1),
		strings.Replace(sample, `"schema_version":10`, `"schema_version":9`, 1),
		strings.Replace(sample, `"read":1`, `"read":4`, 1),
		strings.Replace(sample, `"write":0`, `"write":null`, 1),
		strings.Replace(sample, `"tasks":[]`, `"tasks":[null]`, 1),
		sample + "{}",
	} {
		check(input, probe, false)
	}
	for _, flags := range []string{
		"-check-token-archive", "-check-token-archive=", "-check-token-archive demo",
		probe + " " + probe, probe + " extra", "extra " + probe, "-- " + probe,
		probe + " -doctor", probe + " -check", "-check-state live " + probe,
		probe + " -check-plan-rejections live", probe + " -data ignored",
		probe + " -version", "-h " + probe, probe + " -help",
	} {
		check(sample, flags, false)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
		t.Fatal("archive probe touched the working directory", err)
	}
}
