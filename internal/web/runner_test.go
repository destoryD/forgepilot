package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

type runnerHTTPError struct{}

func (runnerHTTPError) Error() string        { return "private-socket-path" }
func (runnerHTTPError) RunnerReason() string { return "unreachable" }

func runnerResponse(t *testing.T, raw string, sampled bool) pilot.RunnerStatus {
	t.Helper()
	var got pilot.RunnerStatus
	var fields map[string]json.RawMessage
	if strings.Contains(raw, "private-") || json.Unmarshal([]byte(raw), &got) != nil || json.Unmarshal([]byte(raw), &fields) != nil {
		t.Fatal("runner view exposed a private string or invalid JSON")
	}
	keys := strings.Fields("mode kind status ready paused storage_fault workers active queued held testing slots cpu memory_mib pids required_images started_at consecutive_failures checks failed_checks")
	if sampled {
		keys = append(keys, "checked_at", "changed_at", "latency_ms")
		if got.Status == "unavailable" {
			keys = append(keys, "reason")
		}
	}
	for _, k := range keys {
		if len(fields[k]) == 0 || string(fields[k]) == "null" {
			t.Fatal("runner view missing field", k)
		}
		delete(fields, k)
	}
	if len(fields) != 0 || got.StartedAt.IsZero() {
		t.Fatal("runner view contained unexpected fields or a missing start time")
	}
	return got
}

func TestRunnerHTTPDemo(t *testing.T) {
	e, h, _ := accountServer(t, "")
	if err := e.Create("demo/checkout", "private-task", "private-details"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"runner", "v1/runner"} {
		got := runnerResponse(t, accountHTTP(t, h, "", path, "", 200), false)
		if got.Kind != "demo" || got.Mode != "demo" || got.Status != "demo" || !got.Ready ||
			got.Slots != 0 || got.CPU != 0 || got.MemoryMiB != 0 || got.PIDs != 0 || got.RequiredImages != 0 ||
			got.Workers != 2 || got.Queued != 1 || got.Checks != 0 || got.FailedChecks != 0 || got.ConsecutiveFailures != 0 {
			t.Fatal("demo reported fake Docker capacity or observations", got)
		}
	}
}

func TestRunnerHTTPAdminReadOnly(t *testing.T) {
	const root = "private-admin-token"
	cfg := pilot.Defaults()
	cfg.Data, cfg.Mode, cfg.Workers = t.TempDir(), "live", 3
	cfg.Model, cfg.Endpoint = "private-model", "https://private-endpoint.invalid"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Sandbox = &agent.Sandbox{Slots: 5, CPU: 1.2345678914, MemoryMiB: 1536, PIDs: 640}
	for i, name := range []string{"private-owner/first", "private-owner/second", "private-owner/third"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: []string{"private-a", "private-a", "private-b"}[i], Command: []string{"private-check"}})
	}
	cfg.Disabled = []string{cfg.Repos[2].Name}
	var offline struct{ pilot.Forge }
	e, err := pilot.Open(cfg, offline, &agent.Client{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Error("status read started a sandbox")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	var checks atomic.Int32
	e.SetRunnerProbe(func(context.Context) error {
		checks.Add(1)
		return runnerHTTPError{}
	})
	h := Handler(e, root)
	paths := []string{"runner", "v1/runner"}
	for _, role := range []string{"operator", "viewer", "approver"} {
		for _, repos := range [][]string{nil, {cfg.Repos[0].Name}} {
			token, _, err := e.MintForRepos(role, role, 1, repos)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				if strings.Contains(accountHTTP(t, h, token, path, "", 403), "required_images") {
					t.Fatal("leaked deployment limits")
				}
				req := httptest.NewRequest("HEAD", "/api/"+path, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden {
					t.Fatal("unauthorized HEAD", rec.Code)
				}
			}
		}
	}
	for _, path := range paths {
		accountHTTP(t, h, "", path, "", 401)
		accountHTTP(t, h, "invalid", path, "", 401)
		accountHTTP(t, h, root, path, "{}", 404)
	}
	tag, _ := e.Changes()
	for _, path := range paths {
		got := runnerResponse(t, accountHTTP(t, h, root, path, "", 200), false)
		if got.Mode != "live" || got.Kind != "sidecar" || got.Status != "pending" || got.Ready || !got.Paused || got.StorageFault ||
			got.Workers != 3 || got.Slots != 5 || got.RequiredImages != 2 || got.CPU != 1.234567891 || got.MemoryMiB != 1536 || got.PIDs != 640 {
			t.Fatal("incorrect startup view", got)
		}
	}
	if checks.Load() != 0 {
		t.Fatal("GET triggered runner checks")
	}

	// Let the real scheduler perform one fake probe while scheduling is
	// paused. Subsequent requests may only read that completed observation.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(3 * time.Second)
	for e.RunnerStatus().Checks == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	for _, path := range paths {
		got := runnerResponse(t, accountHTTP(t, h, root, path, "", 200), true)
		if got.Status != "unavailable" || got.Reason != "unreachable" || got.Ready || got.Checks != 1 ||
			got.FailedChecks != 1 || got.ConsecutiveFailures != 1 || got.CheckedAt.IsZero() || got.ChangedAt != got.CheckedAt ||
			got.LatencyMS == nil || *got.LatencyMS < 0 {
			t.Fatal("missing completed probe", got)
		}
	}
	if current, _ := e.Changes(); tag != current || checks.Load() != 1 {
		t.Fatal("reading current observations advanced a task cursor or triggered a probe")
	}
}
