package main

import (
	"os"
	"path/filepath"
	"testing"
)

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
