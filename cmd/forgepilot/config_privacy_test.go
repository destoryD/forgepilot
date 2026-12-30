package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
	"forgepilot/internal/web"
)

func TestConfigCredentialGuardWiredBeforeOpeningState(t *testing.T) {
	for _, key := range []string{"FORGEPILOT_APP_ID", "FORGEPILOT_INSTALLATION_ID", "FORGEPILOT_PRIVATE_KEY_FILE"} {
		t.Setenv(key, "")
	}
	for name, value := range map[string]string{
		"FORGEPILOT_TOKEN":                "offline-dashboard-credential",
		"FORGEPILOT_GITHUB_TOKEN":         "offline-github",
		"FORGEPILOT_WEBHOOK_SECRET":       "",
		"FORGEPILOT_MODEL_KEY":            "offline-main",
		"FORGEPILOT_PROVIDER_EXTRA_KEY":   "offline-extra",
		"FORGEPILOT_PROVIDER_EXTRA_KEY_2": "offline-rotated",
	} {
		t.Setenv(name, value)
		t.Setenv(name+"_FILE", "")
	}
	cfg := pilot.Defaults()
	cfg.Mode = "live"
	cfg.Endpoint = "https://gateway.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Providers = []pilot.Provider{{ID: "extra", Endpoint: "https://second.invalid/v1"}}
	cfg.ModelKeyEnvs = map[string][]string{"extra": {"FORGEPILOT_PROVIDER_EXTRA_KEY_2"}}
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "demo", Command: []string{"check"}}}
	file := filepath.Join(t.TempDir(), "config.json")
	// A regular file as data_dir also prevents an accidental listen if
	// a regression skips credential validation.
	cfg.Data = file
	prior := os.Args
	defer func() { os.Args = prior }()
	os.Args = []string{"forgepilot", "-config", file, "-runner-socket", "unused"}
	for _, model := range []string{"offline-main", "offline-extra", "prefix-offline-rotated"} {
		cfg.Model = model
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err = run(); !errors.Is(err, pilot.ErrConfigCredential) {
			t.Fatal("configured credential reached state startup")
		}
	}
	cfg.Model = "writer"
	cfg.Scanners = []string{"offline-rotated"}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = run(); err == nil || strings.Contains(err.Error(), "offline-rotated") {
		t.Fatal("early validation returned secret material")
	}
}

func TestConfigCredentialGuardValidationEndpoint(t *testing.T) {
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	const key = "opaque-model-key"
	e, err := pilot.Open(cfg, nil, &agent.Client{APIKey: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := web.Handler(e, "admin-test")
	req := httptest.NewRequest("POST", "/api/config/validate", strings.NewReader(`{"mode":"live","scanners":["invalid-opaque-model-key"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer admin-test")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 409 || strings.Contains(w.Body.String(), key) || !strings.Contains(w.Body.String(), pilot.ErrConfigCredential.Error()) {
		t.Fatal("validation returned a field containing credentials")
	}
}
