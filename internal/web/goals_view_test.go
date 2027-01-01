package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func goalReader(t *testing.T, handler http.Handler) func(string, string, string, int) *httptest.ResponseRecorder {
	t.Helper()
	return func(token, path, prior string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		tag := w.Header().Get("ETag")
		if w.Code != code || code == 304 && (tag != prior || w.Body.Len() != 0) ||
			code == 200 && (tag == "" || tag == prior || !json.Valid(w.Body.Bytes())) ||
			code >= 400 && tag != "" {
			t.Fatalf("%s status %d want %d, ETag %q", path, w.Code, code, tag)
		}
		return w
	}
}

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
	get := goalReader(t, handler)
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

func TestGoalSummaryHTTP(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data, cfg.Daily = t.TempDir(), 100
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/other", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	get := goalReader(t, Handler(e, "admin"))
	reader, grant, err := e.MintForRepos("goal scope", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(repo string, n int) string {
		t.Helper()
		title := fmt.Sprintf("Goal-%d", n)
		id, created, err := e.CreateGoal(pilot.GoalRequest{Repo: repo, Title: title, Description: "details-" + title, Steps: []pilot.GoalStep{{Title: "Build", Description: "instructions-" + title, Milestone: "First"}}})
		if err != nil || !created {
			t.Fatal("create", err)
		}
		return id
	}
	const path = "goals?view=summary"
	empty := get(reader, path, "", 200)
	if !strings.Contains(empty.Body.String(), `"goals":[]`) {
		t.Fatal("empty board")
	}
	oldest := create("demo/checkout", 1)
	for i := 2; i <= 20; i++ {
		create("demo/checkout", i)
	}
	create("demo/other", 99)
	full := get(reader, "goals", "", 200)
	small := get(reader, "v1/"+path, full.Header().Get("ETag"), 200)
	if !bytes.Equal(full.Body.Bytes(), small.Body.Bytes()) {
		t.Fatal("private plan affected summary threshold")
	}
	latest := create("demo/checkout", 21)
	private := create("demo/other", 100)
	short := get(reader, path, small.Header().Get("ETag"), 200)
	tag := short.Header().Get("ETag")
	notFound := get(reader, "v1/"+path+"&focus=0000000000000000", tag, 200)
	hidden := get(reader, path+"&focus="+private, notFound.Header().Get("ETag"), 200)
	if !bytes.Equal(short.Body.Bytes(), hidden.Body.Bytes()) || !bytes.Equal(short.Body.Bytes(), notFound.Body.Bytes()) ||
		strings.Contains(short.Body.String(), "demo/other") || strings.Contains(short.Body.String(), private) ||
		!strings.Contains(short.Body.String(), "details-Goal-21") || strings.Count(short.Body.String(), `"summary":true`) != 20 {
		t.Fatal("inaccessible or missing focus failed to select first visible plan")
	}
	get(reader, path+"&focus="+latest, tag, 200)
	focused := get(reader, "v1/"+path+"&focus="+oldest, tag, 200)
	prior := focused.Header().Get("ETag")
	if !strings.Contains(focused.Body.String(), `"description":"details-Goal-1"`) || strings.Contains(focused.Body.String(), "instructions-Goal-21") ||
		strings.Count(focused.Body.String(), `"description":`) != 2 || focused.Header().Get("X-State-Tag") != short.Header().Get("X-State-Tag") {
		t.Fatal("focus did not isolate the selected plan")
	}
	get(reader, "goals?focus="+oldest+"&view=summary", prior, 304)
	get(reader, "v1/goals", prior, 200)
	edit := get("admin", path+"&focus="+oldest, prior, 200)
	for _, field := range []string{`"queue_revision":`, `"queue_actions":`} {
		if strings.Contains(focused.Body.String(), field) || strings.Count(edit.Body.String(), field) != 1 {
			t.Fatal("queue controls must be limited to the expanded, editable goal")
		}
	}
	get("", path, prior, 401)
	for _, invalid := range []string{
		"view=", "view=full", "view=SUMMARY", "focus=" + oldest, "view=summary&focus=", "view=summary&focus=1",
		"view=summary&focus=0123456789abcdef0", "view=summary&focus=0123456789abcdeF", "view=summary&focus=0123456789abcdeg",
		"view=summary&focus=%FF", "view=summary&focus=%zz", "view=summary&unknown=1", "view=summary&view=summary",
		"view=summary&focus=" + oldest + "&%66ocus=" + oldest, "view=summary;focus=" + oldest, "view=summary&", "&view=summary",
		"view=summary&&focus=" + oldest, "view=summary&focus=" + strings.Repeat("a", 4096),
	} {
		get(reader, "v1/goals?"+invalid, prior, 400)
	}
	if err := e.RevokeToken(grant.ID); err != nil {
		t.Fatal(err)
	}
	get(reader, path+"&focus="+oldest, prior, 401)
}
