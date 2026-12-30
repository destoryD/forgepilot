package main

import (
	"os"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestControlVersion(t *testing.T) {
	// A probe must not consume conflicting credentials, read a deployment
	// file or start an offline demo in the empty working directory.
	const marker = "private-control-version-marker"
	t.Setenv("FORGEPILOT_TOKEN", marker)
	t.Setenv("FORGEPILOT_TOKEN_FILE", marker)
	t.Chdir(t.TempDir())
	args, stdout, stderr := os.Args, os.Stdout, os.Stderr
	defer func() { os.Args, os.Stdout, os.Stderr = args, stdout, stderr }()
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"-version"}, true},
		{[]string{"--version"}, true},
		{[]string{"-version", "-version"}, false},
		{[]string{"-version=false"}, false},
		{[]string{"-version=" + marker}, false},
		{[]string{"-h", "-version"}, false},
		{[]string{"-version", marker}, false},
		{[]string{marker, "-version"}, false},
		{[]string{"--", "-version"}, false},
		{[]string{"-check", "-version"}, false},
		{[]string{"-version", "-config", marker}, false},
		{[]string{"-version", "-doctor"}, false},
		{[]string{"-version", "-check-state", "live"}, false},
	} {
		console, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		os.Args = append([]string{"forgepilot"}, tc.args...)
		os.Stdout, os.Stderr = console, console
		result := run()
		if err := console.Close(); err != nil {
			t.Fatal(err)
		}
		out, err := os.ReadFile(console.Name())
		want := ""
		if tc.ok {
			want = "forgepilot " + pilot.SoftwareVersion + "\n"
		}
		if err != nil || (result == nil) != tc.ok || result != nil && strings.Contains(result.Error(), marker) || string(out) != want {
			t.Fatalf("wrong control version output or status for %v", tc.args)
		}
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
		t.Fatal("control probe touched the working directory")
	}
}
