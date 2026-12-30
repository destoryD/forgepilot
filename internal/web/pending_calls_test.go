package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestTaskPendingCallsHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint = "live", t.TempDir(), "https://model.invalid/v1"
	cfg.Model, cfg.Reviewer, cfg.Approval = "writer", "critic", true
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Team = &pilot.AgentTeam{Main: agent.Profile{Prompt: "private-operator-guidance"}}
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	// The model transport stops after durable registration. No network
	// listeners, upstream credentials, Docker or repository writes.
	started, release := make(chan struct{}, 1), make(chan struct{})
	transport := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var req struct{ Model string }
		if r.URL.String() != cfg.Endpoint+"/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil {
			return nil, fmt.Errorf("unexpected request")
		}
		var answer string
		switch req.Model {
		case "writer":
			select {
			case started <- struct{}{}:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			answer = `{"summary":"fix","edits":[{"path":"src/x","before":"old","after":"new"}]}`
		case "critic":
			answer = `{"approved":true,"feedback":"ok"}`
		default:
			return nil, fmt.Errorf("unexpected role")
		}
		reply := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`, answer)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	gh := &planIndexForge{files: map[string]string{"src/x": "old"}}
	model := &agent.Client{HTTPClient: &http.Client{Transport: transport}}
	e, err := pilot.Open(cfg, gh, model, func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if files["src/x"] != "new" {
			return "", fmt.Errorf("missing generated change")
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	path := queueGateTask(t, h)
	mint := func(role string, repos ...string) string {
		t.Helper()
		key, _, err := e.MintForRepos(role, role, 1, repos)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	readers := []string{mint("viewer"), mint("operator"), mint("approver"), mint("operator", "demo/checkout")}
	outside := mint("viewer", "demo/other")
	get := func(key, prefix, prior string, status int) (string, string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/"+prefix+path, nil)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		tag := w.Header().Get("ETag")
		if w.Code != status || tag == "" || (tag == prior) != (status == 304) ||
			w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-State-Tag") == "" || status == 304 && w.Body.Len() != 0 {
			t.Fatalf("unexpected conditional task response: status %d, want %d", w.Code, status)
		}
		return w.Body.String(), tag
	}
	absent := func(raw string) {
		t.Helper()
		if strings.Contains(raw, `"pending_calls"`) {
			t.Fatal("pending calls exposed outside active admin detail")
		}
	}
	queued, before := get(fixtureRoot, "", "", 200)
	absent(queued)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("writer was never dispatched")
	}
	raw, live := get(fixtureRoot, "v1/", before, 200)
	var detail struct {
		pilot.Task
		Pending []struct {
			Name, Stage, Model, Provider string
			Attempt                      int
			Fallback                     *bool
			Started                      time.Time `json:"started_at"`
			Estimate                     float64   `json:"estimate_usd"`
		} `json:"pending_calls"`
	}
	if json.Unmarshal([]byte(raw), &detail) != nil || detail.Status != "running" || detail.Cost != 0 ||
		len(detail.Calls) != 0 || len(detail.Pending) != 1 {
		t.Fatal("registration missing or counted as a charge")
	}
	row := detail.Pending[0]
	if row.Attempt != 1 || row.Stage != "code" || row.Name != "主 Agent" || row.Model != "writer" ||
		row.Provider != "default" || row.Fallback == nil || *row.Fallback || row.Started.IsZero() || row.Estimate != .06 {
		t.Fatal("incorrect pending role or estimate")
	}
	for _, secret := range []string{"inflight_calls", "attempt_started_at", `"slot"`, "private-operator-guidance", "model.invalid", fixtureRoot} {
		if strings.Contains(raw, secret) {
			t.Fatal("private registration metadata disclosed")
		}
	}
	get(fixtureRoot, "", live, 304)
	for _, key := range readers {
		body, tag := get(key, "v1/", live, 200)
		absent(body)
		get(key, "", tag, 304)
	}
	absent(accountHTTP(t, h, outside, path, "", 404))
	absent(accountHTTP(t, h, "", path, "", 401))
	for _, view := range []string{"tasks", "state", "state?view=summary", "state?view=report", "attempts?id=" + detail.ID} {
		absent(accountHTTP(t, h, fixtureRoot, "v1/"+view, "", 200))
	}
	close(release)
	// Wait on the real engine's generation notifications, not a sleep.
	for {
		_, changed := e.Changes()
		var current pilot.Task
		body := accountHTTP(t, h, fixtureRoot, path, "", 200)
		if json.Unmarshal([]byte(body), &current) != nil {
			t.Fatal("invalid task response")
		}
		if current.Status == "awaiting_approval" {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("settlement timed out", current.Status)
		}
	}
	final, settled := get(fixtureRoot, "", live, 200)
	absent(final)
	var task pilot.Task
	if json.Unmarshal([]byte(final), &task) != nil || len(task.Calls) != 2 || task.Calls[0].Model != "writer" ||
		task.Calls[1].Model != "critic" || task.Cost != .00024 {
		t.Fatal("missing or duplicate settlement")
	}
	get(fixtureRoot, "v1/", settled, 304)
}
