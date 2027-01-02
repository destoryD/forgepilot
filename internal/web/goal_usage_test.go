package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestGoalUsageHTTP(t *testing.T) {
	const repo, private = "demo/checkout", "demo/private"
	e := reportEncodingEngine(t, repo, private, map[string]any{"tasks": reportEncodingTasks(repo, 1)})
	selected := queueGoal(t, e, repo, "Selected plan")
	other := queueGoal(t, e, repo, "Another plan")
	hidden := queueGoal(t, e, private, "Private plan")
	reader, grant, err := e.MintForRepos("goal usage", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	get := goalReader(t, Handler(e, fixtureRoot))
	const usage = "state?view=usage"
	const prefix = usage + "&goal="
	path := prefix + selected.ID
	global := get(reader, usage, "", 200)
	scoped := get(reader, path, global.Header().Get("ETag"), 200)
	tag, state := scoped.Header().Get("ETag"), scoped.Header().Get("X-State-Tag")
	if state == "" || state != global.Header().Get("X-State-Tag") || scoped.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatal("goal usage lost the authorized state generation or content negotiation")
	}
	// Queued steps still belong to the goal. No global ledger, independent
	// planning history or labels from unrelated calls should be returned.
	var body map[string]any
	if err := json.Unmarshal(scoped.Body.Bytes(), &body); err != nil || len(body) != 9 ||
		body["view"] != "goal_usage" || body["repo"] != repo || body["goal_id"] != selected.ID ||
		body["mode"] != "live" || body["day"] == nil || body["step_count"] != float64(2) || body["cost_usd"] != float64(0) {
		t.Fatal("unexpected goal usage response", err, body)
	}
	labels, ok := body["labels"].([]any)
	tasks, valid := body["tasks"].([]any)
	if !ok || len(labels) != 0 || !valid || len(tasks) != len(selected.Steps) {
		t.Fatal("unexpected goal steps or unrelated labels")
	}
	for i, step := range selected.Steps {
		task := tasks[i].(map[string]any)
		if calls, ok := task["agent_calls"].([]any); !ok || len(calls) != 0 || task["id"] != step.ID || task["repo"] != repo {
			t.Fatal("missing, reordered or unrelated goal step", i)
		}
	}
	cached := get(reader, "v1/state?goal="+selected.ID+"&view=usage", tag, 304)
	if cached.Header().Get("X-State-Tag") != state {
		t.Fatal("conditional alias lost its state tag")
	}
	get(reader, usage, tag, 200)
	get(reader, prefix+other.ID, tag, 200)
	get(fixtureRoot, path, tag, 200)
	privateView := get(fixtureRoot, prefix+hidden.ID, "", 200)
	get(reader, prefix+hidden.ID, privateView.Header().Get("ETag"), 404)
	get(reader, "v1/"+prefix+"0123456789abcdef", tag, 404)
	get("", path, tag, 401)
	for _, q := range []string{
		"", "&view=usage", "view=usage&",
		"goal=" + selected.ID, "view=&goal=" + selected.ID, "view=summary&goal=" + selected.ID,
		"view=report&goal=" + selected.ID, "view=full&goal=" + selected.ID, "view=goal_usage&goal=" + selected.ID,
		"view=usage&goal", "view=usage&goal=", "view=usage&goal=0123456789abcde", "view=usage&goal=0123456789abcdef0",
		"view=usage&goal=0123456789abcdeF", "view=usage&goal=0123456789abcdeg", "view=usage&goal=%FF", "view=usage&goal=%zz",
		"view=usage&&goal=" + selected.ID, "view=usage&goal=" + selected.ID + "&", "view=usage;goal=" + selected.ID,
		"view=usage&goal=" + selected.ID + "&%67oal=" + selected.ID, "view=usage&view=usage&goal=" + selected.ID,
		"view=usage&goal=" + selected.ID + "&repo=" + repo,
	} {
		get(reader, "v1/state?"+q, tag, 400)
	}
	if err := e.Action(selected.Steps[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	changed := get(reader, path, tag, 200)
	if changed.Header().Get("X-State-Tag") == state || !strings.Contains(changed.Body.String(), `"status":"cancelled"`) {
		t.Fatal("step change did not invalidate goal usage")
	}
	if err := e.RevokeToken(grant.ID); err != nil {
		t.Fatal(err)
	}
	get(reader, path, changed.Header().Get("ETag"), 401)
}

func TestGoalUsageGzip(t *testing.T) {
	// Restore a real plan with enough settled calls to exceed the threshold.
	seed, file := webhookServer(t)
	goal := queueGoal(t, seed, "demo/checkout", "Metered steps")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var state pilot.State
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	for _, task := range state.Tasks {
		task.Status, task.Attempt, task.Cost = "merged", 1, .625
		for range 80 {
			task.Calls = append(task.Calls, pilot.CallRecord{
				Time: task.Created, Status: "ok", Attempt: 1, Stage: "code", Name: "writer", Model: "model-a", Provider: "default",
				Usage: agent.Usage{Input: 1000, Output: 100, CacheRead: 400}, Cost: .0078125,
			})
		}
	}
	e := reportEncodingEngine(t, goal.Repo, "demo/private", map[string]any{"goals": state.Goals, "tasks": state.Tasks})
	h := Handler(e, fixtureRoot)
	path := "state?view=usage&goal=" + goal.ID
	plain := goalReader(t, h)(fixtureRoot, path, "", 200)
	if plain.Body.Len() < minSummaryGzip || !strings.Contains(plain.Body.String(), `"cost_usd":1.25`) {
		t.Fatal("expected a large goal usage response with the two step costs")
	}
	encoded := func(prior string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+fixtureRoot)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("X-State-Tag") != plain.Header().Get("X-State-Tag") {
			t.Fatal("missing goal usage headers", w.Header())
		}
		return w
	}
	res := encoded(plain.Header().Get("ETag"))
	tag := res.Header().Get("ETag")
	if res.Code != 200 || res.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(tag, `"auto.`) {
		t.Fatal("goal usage not compressed", res.Code, res.Header())
	}
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(z)
	if err != nil || z.Close() != nil || !bytes.Equal(decoded, plain.Body.Bytes()) {
		t.Fatal("gzip changed the goal usage projection", err)
	}
	if hit := encoded(tag); hit.Code != 304 || hit.Body.Len() != 0 || hit.Header().Get("ETag") != tag {
		t.Fatal("conditional gzip request did not match")
	}
	goalReader(t, h)(fixtureRoot, path, tag, 200)
}
