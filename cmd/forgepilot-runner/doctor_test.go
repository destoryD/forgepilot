package main

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

// Each child receives an explicit environment. No operator credentials,
// daemon settings, user PATH or application configuration are inherited.
func TestRunnerDoctorChild(t *testing.T) {
	if os.Getenv("RUNNER_DOCTOR_TEST") != "yes" {
		return
	}
	t.Setenv("FORGEPILOT_LOG_FORMAT", "json")
	os.Args = append([]string{"forgepilot-runner"}, flag.Args()...)
	main()
}

func TestRunnerCredentialGuard(t *testing.T) {
	if hasCredentials([]string{"FORGEPILOT_TOKEN=", "FORGEPILOT_LOG_LEVEL=error", "DOCKER_HOST=unix:///var/run/docker.sock"}) {
		t.Fatal("legitimate daemon settings rejected")
	}
	for _, key := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY_2_FILE", "FORGEPILOT_TOKEN_FILE", "FORGEPILOT_PROVIDER_X_KEY", "FORGEPILOT_WEBHOOK_SECRET_FILE", "FORGEPILOT_PRIVATE_KEY_FILE"} {
		if !hasCredentials([]string{key + "=unexpected"}) {
			t.Fatalf("credential variable %s accepted", key)
		}
	}
}

func TestRunnerDoctor(t *testing.T) {
	const private = "private-runner-marker-"
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, private+"runner.sock")
	file := filepath.Join(dir, private+"live.json")
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", filepath.Join(dir, private+"state"), "https://model.invalid/v1", "writer"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "demo/sample", Base: "main", Paths: []string{"src/"}, Image: "fixture:1", Command: []string{"check"}}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	check := func(event, hint string, env, args []string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		flags := []string{"-test.run=^TestRunnerDoctorChild$", "--", "-doctor", "-socket", socket, "-config", file}
		cmd := exec.CommandContext(ctx, exe, append(flags, args...)...)
		cmd.Dir = dir
		cmd.Env = append([]string{"RUNNER_DOCTOR_TEST=yes", "PATH=" + dir}, env...)
		out, err := cmd.CombinedOutput()
		text := string(out)
		if strings.Contains(text, dir) || strings.Contains(text, private) {
			t.Fatal("runner diagnostic exposed private material")
		}
		if event == "" {
			if err != nil || !strings.Contains(text, "Runner preflight passed. No sandbox launched.") {
				t.Fatal("runner did not pass local checks")
			}
		} else if err == nil || !strings.Contains(text, `"msg":"`+event+`"`) ||
			!strings.Contains(text, "Runner preflight: ") || !strings.Contains(text, hint) {
			t.Fatalf("expected static preflight hint for %s (%s)", event, hint)
		}
		for _, path := range []string{cfg.Data, socket} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("runner started or touched state")
			}
		}
	}
	check("invalid_flags", "", nil, []string{"-healthcheck"})
	check("invalid_flags", "", nil, []string{private + "argument"})
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		check("runtime_unavailable", "non-root Linux", nil, nil)
		return
	}
	// A non-root Linux worker sees only this private CLI. An unexpected
	// Docker command cannot succeed or reach any real daemon.
	const docker = `#!/bin/sh
echo private-runner-marker-diagnostic >&2
case "$*" in
  'info --format={{.NCPU}}') echo "$CORES";;
  'image inspect --format={{.Id}} -- fixture:1') test "$MISSING" != yes;;
  *) exit 99;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(docker), 0700); err != nil {
		t.Fatal(err)
	}
	check("configuration_failed", "live configuration", nil, []string{"-config", file + ".missing"})
	for _, key := range []string{"FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN_FILE", "FORGEPILOT_WEBHOOK_SECRET", "FORGEPILOT_MODEL_KEY_2", "FORGEPILOT_PROVIDER_EXTRA_KEY_FILE", "ANTHROPIC_API_KEY"} {
		check("credentials_invalid", "credentials", []string{key + "=" + private + "credential"}, nil)
	}
	check("service_failed", "FORGEPILOT_DOCKER_GID", []string{"CORES=" + private + "unavailable"}, nil)
	check("service_failed", "sandbox.cpu", []string{"CORES=1"}, nil)
	check("service_failed", "test_image", []string{"CORES=2", "MISSING=yes"}, nil)
	check("", "", []string{"CORES=2"}, nil)
}
