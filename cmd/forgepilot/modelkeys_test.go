package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestModelKeyDeploymentSources(t *testing.T) {
	const direct = "FORGEPILOT_MODEL_KEY_2"
	const fromFile = "FORGEPILOT_MODEL_KEY_EU"
	const mounted = "FORGEPILOT_PROVIDER_SECONDARY_KEY_2"
	cfg := pilot.Config{Mode: "live", Providers: []pilot.Provider{{ID: "secondary"}}, ModelKeyEnvs: map[string][]string{"default": {direct, fromFile}, "secondary": {mounted}}}
	dir := t.TempDir()
	for _, name := range []string{direct, fromFile, mounted} {
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", "")
	}
	t.Setenv(direct, "private-direct")
	write := func(name, value string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv(fromFile+"_FILE", write("file", "private-file\r\n"))
	write(mounted, "private-mounted\n")
	pools, err := modelKeyPools(cfg, dir, "private-first", map[string]string{"secondary": "private-secondary"})
	if err != nil || len(pools) != 2 || pools["default"].Health().Total != 3 || pools["secondary"].Health().Total != 2 {
		t.Fatalf("failed to resolve file, directory mount or env: %v", err)
	}
	cfg.Mode = "demo"
	t.Setenv(fromFile, "ignored")
	if p, err := modelKeyPools(cfg, "", "", nil); err != nil || p != nil {
		t.Fatal("demo tried to load model keys")
	}
}

func TestModelKeyDeploymentRefusesInvalidSecrets(t *testing.T) {
	const name = "FORGEPILOT_MODEL_KEY_2"
	cfg := pilot.Config{Mode: "live", ModelKeyEnvs: map[string][]string{"default": {name}}}
	for _, tc := range []struct{ name, primary, key, file string }{
		{"missing-primary", "", "private-second", ""},
		{"missing-backup", "private-first", "", ""},
		{"same-value", "private-first", "private-first", ""},
		{"invalid-whitespace", "private-first", "bad private-key", ""},
		{"short", "private-first", "abc", ""},
		{"newline", "private-first", "bad\nprivate", ""},
		{"non-ASCII", "private-first", "private-非英文", ""},
		{"oversize", "private-first", strings.Repeat("x", 65537), ""},
		{"conflict", "private-first", "private-second", "private-path"},
		{"missing-file", "private-first", "", "private-path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(name, "")
			t.Setenv(name+"_FILE", "")
			if tc.file != "" {
				t.Setenv(name+"_FILE", filepath.Join(dir, tc.file))
			}
			// A large value cannot be represented in a Windows environment.
			if len(tc.key) > 65536 {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(tc.key), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv(name, tc.key)
			}
			p, err := modelKeyPools(cfg, dir, tc.primary, nil)
			if err == nil || p != nil || strings.Contains(err.Error(), "private") || len(err.Error()) > 250 {
				t.Fatal("invalid credentials were loaded or a value/path was exposed")
			}
		})
	}
}

func TestModelKeyDeploymentRejectsUnauthorizedReference(t *testing.T) {
	cfg := pilot.Config{Mode: "live", Providers: []pilot.Provider{{ID: "secondary"}, {ID: "secondary_key"}, {ID: "anonymous", Anonymous: true}}}
	for _, tc := range []struct {
		id    string
		names []string
	}{
		{"default", nil}, {"default", []string{"FORGEPILOT_TOKEN"}},
		{"default", []string{"FORGEPILOT_GITHUB_TOKEN"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_FILE"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_2_FILE"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_../../file"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_lowercase"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_12345678901234567"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_2", "FORGEPILOT_MODEL_KEY_2"}},
		{"default", []string{"FORGEPILOT_MODEL_KEY_2", "FORGEPILOT_MODEL_KEY_3", "FORGEPILOT_MODEL_KEY_4", "FORGEPILOT_MODEL_KEY_5"}},
		{"secondary", []string{"FORGEPILOT_MODEL_KEY_2"}},
		{"secondary", []string{"FORGEPILOT_PROVIDER_SECONDARY_KEY_KEY"}},
		{"secondary", []string{"FORGEPILOT_PROVIDER_OTHER_KEY_2"}},
		{"anonymous", []string{"FORGEPILOT_PROVIDER_ANONYMOUS_KEY_2"}},
		{"undeployed", []string{"FORGEPILOT_PROVIDER_UNDEPLOYED_KEY_2"}},
		{"sk-private-credential", []string{"sk-private-credential"}},
	} {
		cfg.ModelKeyEnvs = map[string][]string{tc.id: tc.names}
		denied := cfg.ValidateModelKeyEnvs()
		_, err := modelKeyPools(cfg, t.TempDir(), "private-first", map[string]string{"secondary": "private-secondary"})
		if denied == nil || err == nil || denied.Error() != err.Error() || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "FORGEPILOT_") {
			t.Fatal("unauthorized reference reached loader or untrusted input was reported")
		}
	}
}
