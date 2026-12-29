package agent

import (
	"slices"
	"testing"
)

func TestRepeatedFailureSandboxExit(t *testing.T) {
	for _, code := range []int{-1, 0, 124, 125, 126, 127, 128, 137, 143, 255} {
		if testCommandExit(code) {
			t.Fatal("infrastructure exit counted", code)
		}
	}
	for _, code := range []int{1, 2, 42, 123} {
		if !testCommandExit(code) {
			t.Fatal("command failure ignored", code)
		}
	}
	args, err := dockerArgs("worker", "local:1", []string{"go", "test", "./..."})
	if err != nil || !slices.Contains(args, `cd /workspace && tar -xf - || exit 125; exec "$@"`) {
		t.Fatal("setup errors must return a reserved status before the command")
	}
}
