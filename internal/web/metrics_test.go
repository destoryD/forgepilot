package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

func scrape(t *testing.T, handler http.Handler, token string, code int) map[string]float64 {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != code {
		t.Fatalf("metrics response %d, expected %d", w.Code, code)
	}
	body := w.Body.String()
	if code != 200 {
		if strings.Contains(body, "forgepilot_") {
			t.Error("metrics exposed before authentication")
		}
		return nil
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") ||
		w.Header().Get("Cache-Control") != "no-store" || !strings.HasSuffix(body, "\n") {
		t.Fatal("invalid scrape content type, cache policy or terminator")
	}
	if strings.Contains(body, "private-") {
		t.Fatal("metrics exposed a private label or credential")
	}
	values := map[string]float64{}
	types := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if strings.HasPrefix(line, "# HELP ") {
			continue
		}
		fields := strings.Fields(line)
		if strings.HasPrefix(line, "# TYPE ") {
			if len(fields) != 4 || types[fields[2]] != "" || (fields[3] != "counter" && fields[3] != "gauge") {
				t.Fatalf("invalid metadata %q", line)
			}
			types[fields[2]] = fields[3]
			continue
		}
		if len(fields) != 2 {
			t.Fatalf("invalid sample %q", line)
		}
		name, _, _ := strings.Cut(fields[0], "{")
		value, err := strconv.ParseFloat(fields[1], 64)
		_, duplicate := values[fields[0]]
		if types[name] == "" || duplicate || err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			t.Fatalf("invalid sample %q", line)
		}
		values[fields[0]] = value
	}
	return values
}

func TestMetricsAuthAndLiveChanges(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := Handler(e, "private-token")
	scrape(t, handler, "", 401)
	scrape(t, handler, "wrong", 401)
	before := scrape(t, handler, "private-token", 200)
	checkRunnerSeries(t, before, nil)
	if n, ok := before["forgepilot_github_cooldown_seconds"]; !ok || n != 0 {
		t.Fatal("demo cooldown must be zero")
	}
	if n, ok := before["forgepilot_agent_rate_limit_retries"]; !ok || n != 0 {
		t.Fatal("missing retained role retries gauge")
	}
	if before["forgepilot_ready"] != 1 || before["forgepilot_paused"] != 0 ||
		before["forgepilot_agent_call_failure_ratio"] != 0 || before["forgepilot_task_failure_ratio"] != 0 {
		t.Fatal("invalid initial readiness or ratios")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if err := e.Create("demo/checkout", "private-title", "private-description"); err != nil {
		t.Fatal(err)
	}
	e.SetRunnerProbe(func(context.Context) error { return nil })
	after := scrape(t, handler, "private-token", 200)
	checkRunnerSeries(t, after, nil)
	if after["forgepilot_ready"] != 0 || after["forgepilot_runner_unavailable"] != 1 ||
		after["forgepilot_paused"] != 1 || after["forgepilot_tasks{state=\"queued\"}"] != 1 ||
		after["forgepilot_daily_tasks"] != 1 || len(before) != len(after) {
		t.Fatal("stale scrape or cardinality change")
	}
}

// Keep the metrics surface fixed even if more detailed runner diagnostics
// are added to the administrator-only API in the future.
func checkRunnerSeries(t *testing.T, values map[string]float64, sample *pilot.RunnerStatus) {
	t.Helper()
	want := map[string]float64{}
	if sample != nil {
		want["checks_total"] = float64(sample.Checks)
		want["failed_checks_total"] = float64(sample.FailedChecks)
		want["consecutive_failures"] = float64(sample.ConsecutiveFailures)
		want["last_check_timestamp_seconds"] = float64(sample.CheckedAt.Unix())
		want["last_check_duration_seconds"] = float64(*sample.LatencyMS) / 1000
		want["last_change_timestamp_seconds"] = float64(sample.ChangedAt.Unix())
	}
	for key, value := range values {
		name, ok := strings.CutPrefix(key, "forgepilot_runner_")
		if !ok || name == "configured" || name == "unavailable" {
			continue
		}
		if expected, ok := want[name]; !ok || value != expected {
			t.Fatal("unexpected or incorrect runner series", key)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatal("missing runner series", want)
	}
}

func TestMetricsRunnerHTTP(t *testing.T) {
	const root = "private-deployment"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "private-model", "https://private-endpoint.invalid"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "private-owner/repo", Base: "main", Paths: []string{"src/"}, Image: "private-image", Command: []string{"check"}}}
	var offline struct{ pilot.Forge }
	e, err := pilot.Open(cfg, offline, &agent.Client{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Error("scrape started a test job")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	viewer, _, err := e.MintForRepos("monitor", "viewer", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	scoped, _, err := e.MintForRepos("scoped", "viewer", 1, []string{cfg.Repos[0].Name})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(e, root)
	scrape(t, h, scoped, 403)
	accountHTTP(t, h, viewer, "runner", "", 403)
	checkRunnerSeries(t, scrape(t, h, viewer, 200), nil)
	var calls int
	e.SetRunnerProbe(func(context.Context) error { calls++; return runnerHTTPError{} })
	checkRunnerSeries(t, scrape(t, h, viewer, 200), nil)
	if calls != 0 {
		t.Fatal("scrape triggered a probe")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for e.RunnerStatus().Checks == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	got := runnerResponse(t, accountHTTP(t, h, root, "v1/runner", "", 200), true)
	if got.Checks != 1 || got.FailedChecks != 1 || got.Reason != "unreachable" || got.LatencyMS == nil {
		t.Fatal("fake sidecar did not finish a failed check")
	}
	checkRunnerSeries(t, scrape(t, h, viewer, 200), &got)
	raw := accountHTTP(t, h, viewer, "v1/metrics", "", 200)
	if calls != 1 || strings.Contains(raw, "private-") || strings.Contains(raw, got.Reason) {
		t.Fatal("metrics leaked a diagnostic or triggered another check")
	}
	for _, suffix := range []string{"checks_total", "failed_checks_total", "consecutive_failures", "last_check_timestamp_seconds", "last_check_duration_seconds", "last_change_timestamp_seconds"} {
		kind := "gauge"
		if strings.HasSuffix(suffix, "_total") {
			kind = "counter"
		}
		name := "forgepilot_runner_" + suffix
		if strings.Count(raw, "# HELP "+name+" ") != 1 || strings.Count(raw, "# TYPE "+name+" "+kind+"\n") != 1 {
			t.Fatal("wrong Prometheus metadata for", name)
		}
	}
}

type metricForge struct {
	pilot.Forge
	until time.Time
}

func (f *metricForge) RateLimit() error { return &forge.RateLimitError{RetryAt: f.until} }

func TestMetricsGitHubCooldown(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Data, cfg.Mode, cfg.Model, cfg.Endpoint = t.TempDir(), "live", "private-model", "https://private-host.invalid"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "private-account/repo", Base: "main", Paths: []string{"src/"}, Image: "demo", Command: []string{"check"}}}
	gh := &metricForge{until: time.Now().Add(time.Minute)}
	e, err := pilot.Open(cfg, gh, &agent.Client{}, func(context.Context, string, []string, map[string]string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := Handler(e, "private-token")
	const gauge = "forgepilot_github_cooldown_seconds"
	if n := scrape(t, handler, "private-token", 200)[gauge]; n <= 0 || n > 60 {
		t.Fatal("invalid remaining seconds", n)
	}
	gh.until = time.Now().Add(-time.Second)
	if n, ok := scrape(t, handler, "private-token", 200)[gauge]; !ok || n != 0 {
		t.Fatal("expired cooldown must be zero")
	}
}

func TestMetricsRestoredSnapshot(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	task := func(id, state string) *pilot.Task {
		return &pilot.Task{ID: id, Repo: "private-repo", Branch: "private-branch", Base: "main", Max: 1,
			Status: state, Title: "private-title", Diff: "private-patch"}
	}
	first := task("private-one", "failed")
	first.Calls = []pilot.CallRecord{
		{Status: "ok", Name: "private-agent", Model: "private-model", Duration: 1200, Usage: agent.Usage{Input: 5, Output: 4, CacheRead: 2, CacheWrite: 1}},
		{Status: "failed", Provider: "private-provider", Duration: 800, Usage: agent.Usage{Input: 7, Output: 1, CacheRead: 4}},
		{Status: "simulated", Duration: 100, Usage: agent.Usage{Input: 9, Output: 8, CacheWrite: 9}},
	}
	state := pilot.State{Mode: "demo", Schema: 1, Day: time.Now().UTC().Format("2006-01-02"), Spent: 1.5,
		Tasks: []*pilot.Task{first, task("private-two", "merged"), task("private-three", "cancelled")}}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "demo.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	values := scrape(t, metrics(e), "", 200)
	for key, expected := range map[string]float64{
		"agent_calls{outcome=\"ok\"}": 1, "agent_calls{outcome=\"failed\"}": 1, "agent_calls{outcome=\"simulated\"}": 1,
		"model_tokens{direction=\"input\"}": 12, "model_tokens{direction=\"output\"}": 5,
		"model_cache_tokens{operation=\"read\"}": 6, "model_cache_tokens{operation=\"write\"}": 1,
		"agent_call_mean_duration_seconds": 1, "agent_call_failure_ratio": 0.5,
		"task_failure_ratio": 0.5, "daily_spent_usd": 1.5, "daily_budget_usd": cfg.Budget, "reserved_usd": 0,
	} {
		if n, ok := values["forgepilot_"+key]; !ok || n != expected {
			t.Errorf("wanted %s=%v, got %v (present=%t)", key, expected, n, ok)
		}
	}
	for _, key := range []string{"go_goroutines", "go_heap_objects_bytes", "go_user_cpu_seconds_total"} {
		if _, ok := values["forgepilot_"+key]; !ok {
			t.Errorf("missing runtime metric %q", key)
		}
	}
}
