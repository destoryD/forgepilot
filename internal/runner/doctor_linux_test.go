package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// Exercise process termination, the real five-second deadline and a complete
// second inspection. The private CLI cannot reach Docker or a registry.
func TestDoctorRechecksCPUAfterImageTimeout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("PROBE_DIR", dir)
	const mock = `#!/bin/sh
set -eu
echo "$*" >> "$PROBE_DIR/calls"
case "$1" in
  info) echo 2 ;;
  image)
    if [ ! -f "$PROBE_DIR/first" ]; then
      : > "$PROBE_DIR/first"
      exec /bin/sleep 30
    fi ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(mock), 0700); err != nil {
		t.Fatal(err)
	}
	if err := Doctor(t.Context(), fixture("local:1")); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "calls"))
	const expected = "info --format={{.NCPU}}\nimage inspect --format={{.Id}} -- local:1\n"
	if err != nil || string(log) != expected+expected {
		t.Fatalf("expected two full preflights, got %q (%v)", log, err)
	}
}
