package web

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestGoalViewHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/other", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := Handler(e, "admin")
	reader, a, err := e.MintForRepos("goals", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	global, _, err := e.MintToken("all", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	get := func(token, path, prior string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		tag := w.Header().Get("ETag")
		if w.Code != code || code == 304 && (tag != prior || w.Body.Len() != 0) ||
			code == 200 && (tag == "" || tag == prior || !json.Valid(w.Body.Bytes())) ||
			code == 401 && tag != "" {
			t.Fatalf("%s status %d want %d, ETag %q", path, w.Code, code, tag)
		}
		return w
	}
	initial := get(reader, "goals", "", 200)
	if !strings.Contains(initial.Body.String(), `"goals":[]`) {
		t.Fatal(initial.Body.String())
	}
	for _, repo := range cfg.Repos {
		if _, _, err := e.CreateGoal(pilot.GoalRequest{Repo: repo.Name, Title: "Plan " + repo.Name, Steps: []pilot.GoalStep{
			{Title: "Build"}, {Title: "Review", DependsOn: []int{1}},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	scoped := get(reader, "v1/goals", initial.Header().Get("ETag"), 200)
	prior := scoped.Header().Get("ETag")
	state := get(reader, "state?view=summary", "", 200)
	stateTag := state.Header().Get("X-State-Tag")
	cached := get(reader, "goals", prior, 304)
	if stateTag == "" || cached.Header().Get("X-State-Tag") != stateTag || scoped.Header().Get("X-State-Tag") != stateTag ||
		strings.Contains(scoped.Body.String(), "demo/other") {
		t.Fatal("goal projection disagrees with scope or state")
	}
	var expected bytes.Buffer
	if err := json.NewEncoder(&expected).Encode(e.GoalsFor(a)); err != nil || !bytes.Equal(scoped.Body.Bytes(), expected.Bytes()) {
		t.Fatal("changed goal response")
	}
	get(reader, "goals", state.Header().Get("ETag"), 200)
	root := get("admin", "goals", prior, 200)
	if !strings.Contains(root.Body.String(), "demo/other") {
		t.Fatal("missing second repository")
	}
	// Both global readers can see the same bytes, but their validators differ.
	get(global, "goals", root.Header().Get("ETag"), 200)
	get("admin", "v1/goals", root.Header().Get("ETag"), 304)
	id := e.GoalsFor(a).Goals[0].Steps[0].ID
	if err := e.Action(id, "cancel"); err != nil {
		t.Fatal(err)
	}
	changed := get(reader, "goals", prior, 200)
	if !strings.Contains(changed.Body.String(), `"blocked":2`) {
		t.Fatal("stale dependency status")
	}
	if err := e.RevokeToken(a.ID); err != nil {
		t.Fatal(err)
	}
	get(reader, "v1/goals", changed.Header().Get("ETag"), 401)
}
