package pilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/testhttp"
)

func cooldownEngine(t *testing.T, dir string, client *forge.Client) *Engine {
	t.Helper()
	cfg := Defaults()
	cfg.Mode, cfg.Model, cfg.Endpoint, cfg.Data = "live", "test", "https://example.invalid/v1", dir
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []Repo{{Name: "sample/checkout", Base: "main", Paths: []string{"src/"}, Image: "local", Command: []string{"check"}}}
	e, err := Open(cfg, client, &recorder{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("unexpected test")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestGitHubCooldownRestart(t *testing.T) {
	for _, code := range []int{200, 403, 429} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			dir := t.TempDir()
			var requests atomic.Int32
			reset := now().Add(3 * time.Hour).Truncate(time.Second)
			server := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) != 1 || r.Method != "GET" || r.URL.Path != "/repos/sample/checkout/issues" {
					t.Error("unexpected request")
				}
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
				w.WriteHeader(code)
				fmt.Fprint(w, `[{"state":"open","labels":[{"name":"ready"}],"title":"private-title","number":123}]`)
			})
			previous := http.DefaultTransport
			http.DefaultTransport = server.Client.Transport
			defer func() { http.DefaultTransport = previous }()
			c := &forge.Client{BaseURL: server.URL, Token: "private-token"}
			e := cooldownEngine(t, dir, c)
			if err := e.Create("sample/checkout", "Update", "Test quota"); err != nil {
				t.Fatal(err)
			}
			before, _ := e.Changes()
			issues, err := c.Issues(t.Context(), "sample/checkout", "ready")
			if code == 200 {
				if err != nil || len(issues) != 1 || issues[0].Number != 123 {
					t.Fatalf("last successful response was lost: %v %v", issues, err)
				}
			} else if !errors.Is(err, forge.ErrRateLimited) {
				t.Fatalf("expected cooldown, got %v", err)
			}
			if after, _ := e.Changes(); after != before {
				t.Fatal("cooldown modified task revision")
			}
			want := reset.Format(time.RFC3339Nano)
			raw, err := os.ReadFile(filepath.Join(dir, "live.github-cooldown"))
			if err != nil || string(raw) != strconv.Quote(want)+"\n" {
				t.Fatal("unexpected deadline file", err)
			}
			state, err := os.ReadFile(e.path)
			if err != nil || bytes.Contains(state, []byte(want)) || bytes.Contains(state, []byte("private-")) {
				t.Fatal("deadline or network data in snapshot", err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			fresh := &forge.Client{BaseURL: server.URL, Token: "replacement"}
			reopened := cooldownEngine(t, dir, fresh)
			if got := reopened.AllowanceStatus(); got.GitHubRetryAt != want || got.QueueStatus != "github" {
				t.Fatal("lost cooldown", got)
			}
			if m := reopened.Metrics(); m.StorageFault || m.GitHubCooldownSeconds <= 0 {
				t.Fatal("invalid metrics", m)
			}
			if reopened.step(t.Context()) || reopened.db.Tasks[0].Attempt != 0 {
				t.Fatal("scheduled a model call during cooldown")
			}
			if _, err := fresh.Issues(t.Context(), "sample/checkout", "ready"); !errors.Is(err, forge.ErrRateLimited) || requests.Load() != 1 {
				t.Fatal("new request during cooldown", err, requests.Load())
			}
			moved := t.TempDir()
			if err := os.WriteFile(filepath.Join(moved, "live.json"), state, 0600); err != nil {
				t.Fatal(err)
			}
			if other := cooldownEngine(t, moved, &forge.Client{}); other.githubLimit() != nil {
				t.Fatal("JSON-only copy imported client cooldown")
			}
		})
	}
}

func TestGitHubCooldownConcurrent(t *testing.T) {
	dir := t.TempDir()
	future := time.Date(3000, 1, 1, 12, 0, 1, 123456789, time.FixedZone("other", 3600))
	client := &forge.Client{}
	client.SetRateLimitWindow(future, nil)
	e := cooldownEngine(t, dir, client)
	observer := e.githubCooldown
	if got, err := readGitHubCooldown(observer.path); err != nil || !got.Equal(future) {
		t.Fatal("pre-existing window not saved", got, err)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			observer.record(future.Add(time.Duration(i) * time.Minute))
			e.Metrics()
		}()
	}
	wg.Wait()
	latest := future.Add(19 * time.Minute)
	observer.record(future)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next := cooldownEngine(t, dir, client)
	if got := next.AllowanceStatus().GitHubRetryAt; got != latest.UTC().Format(time.RFC3339Nano) {
		t.Fatal("deadline decreased", got)
	}
	e.Close()
	observer.record(latest.Add(time.Hour))
	if got, err := readGitHubCooldown(observer.path); err != nil || !got.Equal(latest) {
		t.Fatal("stale callback crossed the volume lock", got, err)
	}
}

func TestGitHubCooldownReadFailures(t *testing.T) {
	for name, data := range map[string]string{
		"bad": "private-diagnostic", "too-long": strings.Repeat(" ", 100) + `"3000-01-01T00:00:00Z"`,
		"expired": `"2010-01-01T00:00:00Z"`, "invalid": `"3000-04-31T00:00:00Z"`,
		"extra": `"3000-01-01T00:00:00Z" true`, "not-utc": `"3000-01-01T00:00:00+01:00"`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "live.github-cooldown")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			e := cooldownEngine(t, dir, &forge.Client{})
			if e.githubLimit() != nil || e.fault != nil || e.AllowanceStatus().GitHubRetryAt != "" {
				t.Fatal("unusable cooldown blocked engine")
			}
			until := now().Add(time.Hour)
			e.githubCooldown.record(until)
			if got, err := readGitHubCooldown(path); err != nil || !got.Equal(until) {
				t.Fatal("could not replace invalid file", err, got)
			}
		})
	}
}

func TestGitHubCooldownUnavailable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.github-cooldown")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	until := now().Add(time.Hour)
	client := &forge.Client{}
	client.SetRateLimitWindow(until, nil)
	e := cooldownEngine(t, dir, client)
	if e.fault != nil || e.AllowanceStatus().GitHubRetryAt != until.Format(time.RFC3339Nano) || e.db.Paused {
		t.Fatal("metadata error changed primary state or in-memory cooldown")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	// Make storage available again without receiving another response.
	if err := os.Rename(path, path+".conflict"); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	again := cooldownEngine(t, dir, &forge.Client{})
	if !again.db.Paused || again.AllowanceStatus().GitHubRetryAt != until.Format(time.RFC3339Nano) {
		t.Fatal("lost the deadline after storage recovered before shutdown")
	}
}

func TestGitHubCooldownDemo(t *testing.T) {
	c := Defaults()
	c.Mode, c.Data = "demo", t.TempDir()
	if err := replace(filepath.Join(c.Data, "live.github-cooldown"), now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	client := &forge.Client{}
	e, err := Open(c, client, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.githubCooldown != nil || client.RateLimit() != nil || e.AllowanceStatus().GitHubRetryAt != "" {
		t.Fatal("demo used live metadata")
	}
}
