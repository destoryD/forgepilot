package main

import (
	"os"
	"testing"

	"forgepilot/internal/pilot"
)

func TestRunnerVersion(t *testing.T) {
	// Works without Linux, a Docker CLI, a socket or a live configuration.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("FORGEPILOT_TOKEN", "forbidden-at-normal-startup")
	console, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	args, stdout, stderr := os.Args, os.Stdout, os.Stderr
	defer func() { os.Args, os.Stdout, os.Stderr = args, stdout, stderr }()
	os.Stdout, os.Stderr = console, console
	os.Args = []string{"forgepilot-runner", "-version"}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	for _, mixed := range [][]string{{"-version", "-healthcheck"}, {"-doctor", "-version"}, {"-socket", "private-path", "-version"}} {
		os.Args = append([]string{"forgepilot-runner"}, mixed...)
		if err := run(); err == nil {
			t.Fatal("runner accepted mixed version flags")
		}
	}
	if err := console.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := os.ReadFile(console.Name()); err != nil || string(out) != "forgepilot-runner "+pilot.SoftwareVersion+"\n" {
		t.Fatal("unexpected runner version output")
	}
}
