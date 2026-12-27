package agent

import (
	"archive/tar"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDockerArgs(t *testing.T) {
	command := []string{"go", "test", "./...", "-run", "name with spaces; *"}
	args, err := dockerArgs("worker", "example.org:5000/image:v1", command)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--rm", "--read-only", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534", "--entrypoint=/bin/sh", "--memory=1g", "--pull=never", "--pids-limit=256", "HTTPS_PROXY="} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	if !slices.Equal(args[len(args)-len(command):], command) {
		t.Error("changed argv")
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--volume") || strings.HasPrefix(arg, "--mount") || arg == "-v" || strings.Contains(arg, "docker.sock") {
			t.Fatalf("unsafe argument %q", arg)
		}
	}
	for _, image := range []string{"--privileged", "a b", "image\n", ""} {
		if _, err := dockerArgs("worker", image, command); err == nil {
			t.Errorf("accepted invalid image %q", image)
		}
	}
	for _, cmd := range [][]string{nil, {""}, {"-x"}, {"test", "\x00"}} {
		if _, err := dockerArgs("worker", "example:1", cmd); err == nil {
			t.Errorf("accepted invalid argv %q", cmd)
		}
	}
}

func TestArchive(t *testing.T) {
	for _, name := range []string{"..", "../x", "a/../../b", "/absolute", "a\\b", "C:/tmp", "a//b", ".", "bad\nname"} {
		if _, err := archive(map[string]string{name: "x"}); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	src := map[string]string{"a/file": "one", "b/file": "two"}
	r, err := archive(src)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(r)
	for _, name := range []string{"a/file", "b/file"} {
		h, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil || h.Typeflag != tar.TypeReg || h.Mode != 0644 || h.Name != name || string(data) != src[name] {
			t.Fatalf("bad archive entry %v %v", h, err)
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Error("unexpected archive data")
	}
}

func TestLogTail(t *testing.T) {
	var b logTail
	p := strings.Repeat("a", maxTestLog+10)
	for _, s := range []string{p, "xyz", "f"} {
		n, err := b.Write([]byte(s))
		if err != nil || n != len(s) || len(b) > maxTestLog {
			t.Fatal("log overflow")
		}
	}
	if !strings.HasSuffix(string(b), "xyzf") || len(b) != maxTestLog {
		t.Error("lost tail")
	}
}

func TestLinuxSandbox(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if image == "" {
		t.Skip("set FORGEPILOT_TEST_IMAGE to a local Alpine image")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	files := map[string]string{
		"src/project": "ready",
		"check.sh": `set -eu
test "$(cat src/project)" = ready
test "$(id -u)" = 65534
test ! -e /var/run/docker.sock
test ! -e /sys/class/net/eth0
test -w /workspace
test -w /tmp
test "$1" = 'literal *; $(id)'
echo verified
`,
	}
	out, err := Test(ctx, image, []string{"sh", "check.sh", "literal *; $(id)"}, files)
	if err != nil || !strings.Contains(out, "verified") {
		t.Fatalf("sandbox: %v %s", err, out)
	}
	if _, err := Test(ctx, image, []string{"false"}, files); err == nil {
		t.Fatal("failed test accepted")
	}
}
