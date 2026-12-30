package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

// Capture the actual operator-facing output as well as the returned error.
// run registers no logger in these tests, so no other diagnostics are expected.
func controlDoctorOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "console")
	if err != nil {
		t.Fatal(err)
	}
	argv, stdin, stdout, stderr := os.Args, os.Stdin, os.Stdout, os.Stderr
	defer func() { os.Args, os.Stdin, os.Stdout, os.Stderr = argv, stdin, stdout, stderr }()
	os.Args = append([]string{"forgepilot", "-doctor"}, args...)
	os.Stdin, os.Stdout, os.Stderr = f, f, f
	result := run()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output)), result
}

func TestControlDoctor(t *testing.T) {
	const private = "private-doctor-marker-"
	const token, modelKey = private + "dashboard-token", private + "model"
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	for _, key := range []string{"FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_WEBHOOK_SECRET", "FORGEPILOT_MODEL_KEY"} {
		t.Setenv(key, "")
		t.Setenv(key+"_FILE", "")
	}
	for _, key := range []string{"FORGEPILOT_APP_ID", "FORGEPILOT_INSTALLATION_ID", "FORGEPILOT_PRIVATE_KEY_FILE"} {
		t.Setenv(key, "")
	}
	write := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, private+name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	state := filepath.Join(dir, private+"state")
	missing := filepath.Join(dir, private+"missing")
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", state, "https://model.invalid/v1", "writer"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "demo/sample", Base: "main", Paths: []string{"src/"}, Image: "fixture:1", Command: []string{"check"}}}
	config := func(name string) string {
		t.Helper()
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return write(name, raw)
	}
	liveFile := config("live.json")
	cfg.Model = "prefix-" + modelKey
	collision := config("collision.json")
	keyFile := write("bad.pem", []byte(private+"not-a-private-key"))
	tokenFile := write("dashboard", []byte(token+"\r\n"))
	nonASCIIFile := write("non-ascii", []byte(token+"é\n"))
	patFile := write("github", []byte(private+"github\n"))
	malformed := write("bad.json", []byte(`{"secret":"`+private+`"}`))
	// A missing runner socket, no docker executable and no state directory:
	// local input checks must not require any of them.
	live := []string{"-config", liveFile, "-runner-socket", missing}
	demo := []string{"-listen", ":8080", "-data", state}
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		hint string
	}{
		{"demo", demo, nil, ""},
		{"live", live, nil, ""},
		{"live-local-model", live, map[string]string{"FORGEPILOT_MODEL_KEY": ""}, ""},
		{"live-direct-no-docker", []string{"-config", liveFile}, nil, "local Docker client"},
		{"file-token", live, map[string]string{"FORGEPILOT_TOKEN": "", "FORGEPILOT_TOKEN_FILE": tokenFile}, ""},
		{"printable-ascii-token", demo, map[string]string{"FORGEPILOT_TOKEN": "0123456789 abcdef+_!$/=~"}, ""},
		{"non-ascii-token", demo, map[string]string{"FORGEPILOT_TOKEN": strings.Repeat("测", 8)}, "printable ASCII"},
		{"latin1-token-file", live, map[string]string{"FORGEPILOT_TOKEN": "", "FORGEPILOT_TOKEN_FILE": nonASCIIFile}, "printable ASCII"},
		{"invalid-header-byte", live, map[string]string{"FORGEPILOT_TOKEN": token + "\x07x"}, "printable ASCII"},
		{"delete-byte", demo, map[string]string{"FORGEPILOT_TOKEN": token + "\x7fx"}, "printable ASCII"},
		{"missing-token", demo, map[string]string{"FORGEPILOT_TOKEN": ""}, "FORGEPILOT_TOKEN"},
		{"short-token", live, map[string]string{"FORGEPILOT_TOKEN": private}, "24 bytes"},
		{"conflicting-token", live, map[string]string{"FORGEPILOT_TOKEN_FILE": tokenFile}, "never both"},
		{"missing-token-file", live, map[string]string{"FORGEPILOT_TOKEN": "", "FORGEPILOT_TOKEN_FILE": missing}, "FORGEPILOT_TOKEN_FILE"},
		{"missing-github", live, map[string]string{"FORGEPILOT_GITHUB_TOKEN": ""}, "GitHub"},
		{"pat-file-no-app", live, map[string]string{"FORGEPILOT_GITHUB_TOKEN": "", "FORGEPILOT_GITHUB_TOKEN_FILE": patFile}, ""},
		{"pat-inactive-app", live, map[string]string{"FORGEPILOT_APP_ID": " ", "FORGEPILOT_INSTALLATION_ID": "", "FORGEPILOT_PRIVATE_KEY_FILE": "\t"}, ""},
		{"pat-and-app", live, map[string]string{"FORGEPILOT_APP_ID": "234", "FORGEPILOT_INSTALLATION_ID": "972", "FORGEPILOT_PRIVATE_KEY_FILE": missing}, "never both"},
		{"pat-and-app-id", live, map[string]string{"FORGEPILOT_APP_ID": private + "app"}, "never both"},
		{"pat-and-installation", live, map[string]string{"FORGEPILOT_INSTALLATION_ID": "972"}, "never both"},
		{"pat-file-and-app-key", live, map[string]string{"FORGEPILOT_GITHUB_TOKEN": "", "FORGEPILOT_GITHUB_TOKEN_FILE": patFile, "FORGEPILOT_PRIVATE_KEY_FILE": missing}, "never both"},
		{"invalid-app-key", live, map[string]string{"FORGEPILOT_GITHUB_TOKEN": "", "FORGEPILOT_APP_ID": "234", "FORGEPILOT_INSTALLATION_ID": "972", "FORGEPILOT_PRIVATE_KEY_FILE": keyFile}, "GitHub"},
		{"model-file", live, map[string]string{"FORGEPILOT_MODEL_KEY_FILE": missing, "FORGEPILOT_MODEL_KEY": ""}, "primary model"},
		{"shared-hook", live, map[string]string{"FORGEPILOT_WEBHOOK_SECRET": token}, "webhook"},
		{"model-in-config", []string{"-config", collision, "-runner-socket", missing}, nil, "ordinary configuration"},
		{"missing-config", []string{"-config", missing}, nil, "UID 10001"},
		{"bad-config", []string{"-config", malformed}, nil, "config.json"},
		{"demo-runner", []string{"-runner-socket", missing}, nil, "live configuration"},
		{"check", []string{"-check"}, nil, "do not mix"},
		{"health", []string{"-healthcheck"}, nil, "do not mix"},
		{"state", []string{"-check-state", "live"}, nil, "do not mix"},
		{"restore", []string{"-check-restore-review", "live"}, nil, "do not mix"},
		{"positional", []string{private + "unexpected"}, nil, "do not mix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FORGEPILOT_TOKEN", token)
			t.Setenv("FORGEPILOT_MODEL_KEY", modelKey)
			t.Setenv("FORGEPILOT_GITHUB_TOKEN", private+"github")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			out, err := controlDoctorOutput(t, tc.args...)
			if strings.Contains(out, private) || strings.Contains(out, dir) {
				t.Fatal("doctor output exposed a path or private marker")
			}
			if tc.hint == "" {
				if err != nil || !strings.HasPrefix(out, "Control preflight passed.") {
					t.Fatal("local preflight failed")
				}
			} else if err == nil || err.Error() != out || !strings.HasPrefix(out, "Control preflight: ") || !strings.Contains(out, tc.hint) {
				t.Fatalf("expected a single safe diagnostic mentioning %q", tc.hint)
			}
			for _, path := range []string{state, filepath.Join(dir, "data"), missing} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatal("doctor touched state or socket")
				}
			}
		})
	}
	// Direct Compose startup must enforce the same rules as -doctor. A
	// regular file as the data directory prevents any accidental listen
	// should the startup guard regress.
	t.Run("startup", func(t *testing.T) {
		prior := os.Args
		defer func() { os.Args = prior }()
		os.Args = []string{"forgepilot", "-config", liveFile, "-data", liveFile, "-runner-socket", missing}
		t.Setenv("FORGEPILOT_GITHUB_TOKEN", private+"github")
		t.Setenv("FORGEPILOT_TOKEN_FILE", nonASCIIFile)
		if err := run(); err == nil || !strings.Contains(err.Error(), "printable ASCII") || strings.Contains(err.Error(), private) {
			t.Fatal("startup failed to reject an unusable dashboard token safely")
		}
		t.Setenv("FORGEPILOT_TOKEN_FILE", tokenFile)
		t.Setenv("FORGEPILOT_PRIVATE_KEY_FILE", missing)
		if err := run(); err == nil || !strings.Contains(err.Error(), "never both") || strings.Contains(err.Error(), private) {
			t.Fatal("startup failed to reject conflicting GitHub credentials safely")
		}
	})
}
