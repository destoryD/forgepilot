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
	if after["forgepilot_ready"] != 0 || after["forgepilot_runner_unavailable"] != 1 ||
		after["forgepilot_paused"] != 1 || after["forgepilot_tasks{state=\"queued\"}"] != 1 ||
		after["forgepilot_daily_tasks"] != 1 || len(before) != len(after) {
		t.Fatal("stale scrape or cardinality change")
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
