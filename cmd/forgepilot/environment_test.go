package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"forgepilot/internal/pilot"
)

func TestLocalRunnerSlots(t *testing.T) {
	started, release := make(chan struct{}, 2), make(chan struct{})
	defer close(release)
	limited := limitTests(func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
		started <- struct{}{}
		<-release
		return "", nil
	}, 1)
	go limited(t.Context(), "", nil, nil)
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := limited(ctx, "", nil, nil); err != context.Canceled {
		t.Fatal("second test exceeded the deployment limit")
	}
}

func TestAdditionalProviderKeys(t *testing.T) {
	root := t.TempDir()
	c := pilot.Config{Mode: "live", Providers: []pilot.Provider{{ID: "advisor"}, {ID: "local", Anonymous: true}}}
	t.Setenv("FORGEPILOT_MODEL_KEY", "not-shared")
	t.Setenv("FORGEPILOT_PROVIDER_ADVISOR_KEY", "")
	t.Setenv("FORGEPILOT_PROVIDER_ADVISOR_KEY_FILE", "")
	t.Setenv("FORGEPILOT_PROVIDER_LOCAL_KEY", "ignored")
	if _, err := providerSecrets(c, root); err == nil {
		t.Fatal("missing key fell back to primary")
	}
	file := filepath.Join(root, "provider-advisor")
	if err := os.WriteFile(file, []byte("independent\n"), 0600); err != nil {
		t.Fatal(err)
	}
	keys, err := providerSecrets(c, root)
	if err != nil || keys["advisor"] != "independent" || len(keys) != 1 {
		t.Fatal("invalid file provider")
	}
	t.Setenv("FORGEPILOT_PROVIDER_ADVISOR_KEY", "env")
	keys, err = providerSecrets(c, root)
	if err != nil || keys["advisor"] != "env" {
		t.Fatal("invalid env provider")
	}
	t.Setenv("FORGEPILOT_PROVIDER_ADVISOR_KEY_FILE", file)
	if _, err := providerSecrets(c, root); err == nil {
		t.Fatal("conflicting secrets accepted")
	}
	c.Mode = "demo"
	if keys, err = providerSecrets(c, root); err != nil || len(keys) != 0 {
		t.Fatal("demo read a key")
	}
}

func TestContainerSecret(t *testing.T) {
	const name = "FORGEPILOT_TEST_SECRET"
	p := filepath.Join(t.TempDir(), "secret")
	t.Setenv(name, "")
	t.Setenv(name+"_FILE", p)
	if _, err := secret(name); err == nil {
		t.Fatal("missing file ignored")
	}
	if err := os.WriteFile(p, []byte("test-value\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if value, err := secret(name); err != nil || value != "test-value" {
		t.Fatal(err)
	}
	t.Setenv(name, "other")
	if _, err := secret(name); err == nil {
		t.Fatal("ambiguous input accepted")
	}
	t.Setenv(name+"_FILE", "")
	if value, err := secret(name); err != nil || value != "other" {
		t.Fatal(err)
	}
	t.Setenv(name, "other\nunsafe")
	if _, err := secret(name); err == nil {
		t.Fatal("multiline token accepted")
	}
}
