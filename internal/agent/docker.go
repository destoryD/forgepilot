package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const maxTestLog = 16 << 10

// Work with local image names, registries with ports, tags or pinned digests.
var imageRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9./_:-]*(@sha256:[a-f0-9]{64})?$`)

func ValidateTest(image string, command []string) error {
	_, err := dockerArgs("validation", image, command)
	return err
}

func dockerArgs(name, image string, command []string) ([]string, error) {
	if len(image) > 512 || !imageRef.MatchString(image) {
		return nil, fmt.Errorf("invalid Docker image")
	}
	if len(command) == 0 || len(command) > 128 || command[0] == "" || strings.HasPrefix(command[0], "-") {
		return nil, fmt.Errorf("invalid test command")
	}
	for _, arg := range command {
		if len(arg) > 4096 || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("invalid test argument")
		}
	}
	args := []string{
		"run", "--name", name, "--rm", "--pull=never", "--init", "-i",
		"--network=none", "--read-only", "--user=65534:65534", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--pids-limit=256", "--cpus=2",
		"--memory=1g", "--memory-swap=1g", "--log-driver=none",
		"--tmpfs", "/workspace:rw,nosuid,nodev,exec,size=128m,mode=1777",
		"--tmpfs", "/tmp:rw,nosuid,nodev,exec,size=768m,mode=1777",
		"--env", "HOME=/tmp", "--env", "GOCACHE=/tmp/gocache", "--env", "GOTOOLCHAIN=local",
	}
	// Docker's client configuration can inject proxy credentials by default.
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		args = append(args, "--env", key+"=", "--env", strings.ToLower(key)+"=")
	}
	// No shell evaluation of repository data or of the operator's argv.
	args = append(args, "--entrypoint=/bin/sh", image, "-ec", `cd /workspace && tar -xf - && exec "$@"`, "forgepilot")
	return append(args, command...), nil
}

// Stream only regular files, never a writable host mount or Docker socket.
func archive(files map[string]string) (io.Reader, error) {
	if len(files) == 0 || len(files) > 16000 {
		return nil, fmt.Errorf("invalid test archive file count")
	}
	names := make([]string, 0, len(files))
	size := 0
	for name, s := range files {
		if !safePath(name) {
			return nil, fmt.Errorf("unsafe test archive path")
		}
		size += len(s)
		if size > 24<<20 {
			return nil, fmt.Errorf("test archive exceeds 24 MiB")
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	for _, name := range names {
		content := files[name]
		if err := w.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(content)),
		}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, content); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &data, nil
}

type logTail []byte

func (b *logTail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= maxTestLog {
		*b = append((*b)[:0], p[n-maxTestLog:]...)
		return n, nil
	}
	if extra := len(*b) + n - maxTestLog; extra > 0 {
		*b = (*b)[:copy(*b, (*b)[extra:])]
	}
	*b = append(*b, p...)
	return n, nil
}

// Test runs an operator-configured argv inside a disposable Linux container.
// A local image containing /bin/sh, tar and project dependencies is required.
func Test(ctx context.Context, image string, command []string, files map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	name := "forgepilot-" + rand.Text()
	args, err := dockerArgs(name, image, command)
	if err != nil {
		return "", err
	}
	input, err := archive(files)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = input
	var buf logTail
	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	log := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, string(buf))
	if ctx.Err() != nil && cmd.Process != nil {
		// Killing the attached CLI alone can leave the container running.
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = exec.CommandContext(cleanup, "docker", "rm", "--force", name).Run()
		return log, ctx.Err()
	}
	if err != nil {
		return log, fmt.Errorf("Docker test failed: %w", err)
	}
	return log, nil
}
