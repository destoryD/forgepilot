package agent

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestSandboxValidate(t *testing.T) {
	for _, limits := range []*Sandbox{
		nil, {},
		{CPU: 0.25, MemoryMiB: 256, PIDs: 32, WorkspaceMiB: 32, TmpMiB: 64, Slots: 1},
		{CPU: 16, MemoryMiB: 32768, PIDs: 4096, WorkspaceMiB: 4096, TmpMiB: 16384, Slots: 64},
	} {
		if err := limits.Validate(); err != nil {
			t.Errorf("%+v: %v", limits, err)
		}
	}
	for _, limits := range []Sandbox{
		{CPU: 0.249}, {CPU: 16.01}, {CPU: math.NaN()}, {CPU: math.Inf(1)},
		{MemoryMiB: 255}, {MemoryMiB: 32769}, {PIDs: 31}, {PIDs: 4097},
		{WorkspaceMiB: 31}, {WorkspaceMiB: 4097}, {TmpMiB: 63}, {TmpMiB: 16385},
		{Slots: -1}, {Slots: 65},
	} {
		if limits.Validate() == nil {
			t.Errorf("accepted %+v", limits)
		}
		// Direct Test callers must fail before archiving files or starting Docker.
		if _, err := limits.Test(context.Background(), "local:1", []string{"true"}, nil); err == nil || !strings.Contains(err.Error(), "sandbox.") {
			t.Errorf("Test did not enforce %+v: %v", limits, err)
		}
	}
}

func TestSandboxDockerArgs(t *testing.T) {
	command := []string{"go", "test", "./...", "-run", "literal *; $(id)"}
	want, err := dockerArgs("worker", "local:1", command)
	if err != nil {
		t.Fatal(err)
	}
	var limits Sandbox
	if got, err := limits.dockerArgs("worker", "local:1", command); err != nil || !slices.Equal(got, want) {
		t.Fatalf("empty limits changed defaults: %v %v", got, err)
	}
	const config = `{"cpu":1.25,"memory_mib":1536,"pids":64,"workspace_mib":512,"tmp_mib":256,"slots":3}`
	if err := json.Unmarshal([]byte(config), &limits); err != nil {
		t.Fatal(err)
	}
	// Every argument other than the configured numbers must remain identical,
	// including tmpfs protections, cleared proxy variables and literal argv.
	for original, replacement := range map[string]string{
		"--cpus=2":         "--cpus=1.25",
		"--pids-limit=256": "--pids-limit=64",
		"--memory=1g":      "--memory=1536m",
		"--memory-swap=1g": "--memory-swap=1536m",
		"/workspace:rw,nosuid,nodev,exec,size=128m,mode=1777": "/workspace:rw,nosuid,nodev,exec,size=512m,mode=1777",
		"/tmp:rw,nosuid,nodev,exec,size=768m,mode=1777":       "/tmp:rw,nosuid,nodev,exec,size=256m,mode=1777",
	} {
		i := slices.Index(want, original)
		if i < 0 {
			t.Fatalf("missing default %q", original)
		}
		want[i] = replacement
	}
	got, err := limits.dockerArgs("worker", "local:1", command)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("custom limits: %v\ngot  %q\nwant %q", err, got, want)
	}
	if _, err := limits.dockerArgs("worker", "--privileged", command); err == nil {
		t.Error("custom limits bypassed image validation")
	}
	if _, err := limits.dockerArgs("worker", "local:1", []string{"--network=host"}); err == nil {
		t.Error("custom limits bypassed command validation")
	}
}
