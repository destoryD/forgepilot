package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

// Only explicit reindex requests can use this fixture. Planning and replay
// must be possible offline, without fetching an additional snapshot.
type planIndexForge struct {
	pilot.Forge
	snapshots int
	files     map[string]string
}

func (f *planIndexForge) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	f.snapshots++
	return forge.Snapshot{SHA: fmt.Sprintf("%040x", f.snapshots), Files: f.files}, nil
}

func TestGoalPlanIndexHTTP(t *testing.T) {
	const (
		admin    = "test-only-plan-admin"
		modelKey = "test-only-model-key"
		repo     = "private/fixture"
		plan     = "goals/plan"
		preview  = plan + "/preview"
		lookup   = plan + "/lookup"
		key      = "fixture-path-planning-key"
	)
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://provider.invalid/v1", "writer"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, ExcludePaths: []string{"src/private/"}, Image: "sandbox", Command: []string{"check"}}}
	cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "planner", Prompt: "unrelated-operator-guidance"}}}
	files := &planIndexForge{files: map[string]string{
		"src/a.go":                "package checkout\nfunc PrivateSymbol() { /* raw-file-content */ }",
		"src/b.go":                "package checkout",
		"src/omitted.go":          "package checkout",
		"src/private/hidden.go":   "package hidden",
		"src/" + modelKey + ".go": "package checkout",
	}}
	var huge []string
	for i := range 7 {
		name := fmt.Sprintf("src/f%d%s.go", i, strings.Repeat("&", 230))
		files.files[name] = "package large"
		huge = append(huge, name)
	}
	calls, wantCalls := 0, 1
	var quote pilot.PlanQuote
	tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		raw, err := io.ReadAll(r.Body)
		if err != nil || calls != wantCalls || r.Header.Get("Authorization") != "Bearer "+modelKey || r.URL.String() != cfg.Endpoint+"/chat/completions" {
			t.Fatal("unexpected provider call", err)
		}
		for _, secret := range []string{admin, key, modelKey, repo, "PrivateSymbol", "raw-file-content", "omitted", "src/private", "unrelated-operator-guidance", quote.Revision, "indexed_at", "prompt_bytes", fmt.Sprintf("%040x", files.snapshots)} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("extra metadata or content reached model")
			}
		}
		var body struct {
			Messages []struct{ Role, Content string }
		}
		want := `{"title":"Plan checkout","description":"Test billing","context_paths":["src/a.go","src/b.go"]}`
		if wantCalls == 2 {
			want = `{"title":"Plan checkout","description":"Test billing"}`
		}
		if json.Unmarshal(raw, &body) != nil || len(body.Messages) != 2 || body.Messages[0].Role != "system" ||
			body.Messages[1].Role != "user" || body.Messages[1].Content != want ||
			wantCalls == 1 && len(body.Messages[0].Content)+len(want) != quote.PromptBytes {
			t.Fatal("model did not receive exactly the quoted messages")
		}
		content := `{"steps":[{"title":"Inspect src/a.go","description":"protected-output"}]}`
		reply := fmt.Sprintf(`{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`, content)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	var engine *pilot.Engine
	var h http.Handler
	open := func(keys map[string]string) {
		t.Helper()
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
		}
		client := &agent.Client{APIKey: modelKey, HTTPClient: &http.Client{Transport: tr}}
		e, err := pilot.OpenWithProviderKeys(cfg, files, client, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("planning started a sandbox")
			return "", nil
		}, keys, nil)
		if err != nil {
			t.Fatal(err)
		}
		engine, h = e, Handler(e, admin)
	}
	open(nil)
	defer func() { engine.Close() }()
	call := func(token, path, body string, status int) []byte {
		t.Helper()
		method := http.MethodPost
		if body == "" {
			method = http.MethodGet
		}
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		raw := w.Body.Bytes()
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-API-Version") != "1" {
			t.Fatalf("%s returned %d, want %d", path, w.Code, status)
		}
		for _, hidden := range []string{admin, key, modelKey, "PrivateSymbol", "raw-file-content", "Plan checkout", "Test billing"} {
			if bytes.Contains(raw, []byte(hidden)) {
				t.Fatal("API disclosed a credential or private input", path)
			}
		}
		if status >= 400 || strings.HasSuffix(path, "/history") {
			for _, hidden := range []string{"src/", "protected-output", "context_paths", "prompt_bytes"} {
				if bytes.Contains(raw, []byte(hidden)) {
					t.Fatal("error or history disclosed draft or path details", path)
				}
			}
		}
		return raw
	}
	asJSON := func(v any) string {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	input := pilot.PlanInput{Repo: repo, GoalBrief: agent.GoalBrief{Title: "Plan checkout", Description: "Test billing"}, ContextPaths: []string{"src/b.go", "src/a.go"}}
	call("", preview, asJSON(input), 401)
	call(admin, preview, asJSON(input), 409)
	call(admin, "knowledge", `{"repo":"private/fixture"}`, 200)
	for _, role := range []string{"viewer", "approver", "operator"} {
		for _, scope := range [][]string{nil, {repo}} {
			token, _, err := engine.MintForRepos("fixture "+role, role, 1, scope)
			if err != nil {
				t.Fatal(err)
			}
			call(token, preview, asJSON(input), 403)
			call(token, "v1/"+plan, asJSON(input), 403)
			call(token, lookup, asJSON(input), 403)
			call(token, "v1/"+plan+"/history", "", 403)
		}
	}
	for _, raw := range []string{`null`, `[]`, `[null]`, `false`, `["src/a.go",1]`, `[{"path":"src/a.go"}]`, `["1","2","3","4","5","6","7","8","9"]`} {
		body := `{"repo":"private/fixture","title":"example","context_paths":` + raw + `}`
		call(admin, preview, body, 400)
		call(admin, "v1/"+lookup, body, 400)
	}
	call(admin, plan, `{"context_confirmed":null}`, 400)
	call(admin, plan, `{"context_confirmed":"true"}`, 400)
	call(admin, preview, `{"context_paths":["src/a.go"],"context_paths":["src/b.go"]}`, 400)
	call(admin, preview, `{"context_paths":["src/a.go"],"context_confirmed":true}`, 400)
	call(admin, preview, `{"context_paths":["src/a.go"],"symbols":["PrivateSymbol"]}`, 400)
	for _, paths := range [][]string{{"src/private/hidden.go"}, {"src/not-indexed.go"}, {"src/" + modelKey + ".go"}, {"src/a.go", "src/a.go"}, huge} {
		bad := input
		bad.ContextPaths = paths
		call(admin, preview, asJSON(bad), 409)
	}
	readQuote := func() {
		t.Helper()
		raw := call(admin, "v1/"+preview, asJSON(input), 200)
		if json.Unmarshal(raw, &quote) != nil || quote.PlanIndexPreview == nil || !slices.Equal(quote.ContextPaths, []string{"src/a.go", "src/b.go"}) ||
			quote.IndexedAt.IsZero() || quote.Truncated || !bytes.Contains(raw, []byte(`"truncated":false`)) || quote.PromptBytes <= 0 || quote.PromptBytes > 8192 ||
			bytes.Contains(raw, []byte("sha")) || bytes.Contains(raw, []byte("src/omitted.go")) {
			t.Fatal("unsafe or inaccurate preview")
		}
	}
	readQuote()
	req := pilot.PlanRequest{PlanInput: input, Key: key, Confirm: true, Revision: quote.Revision}
	call(admin, plan, asJSON(req), 409)
	req.ContextConfirmed = true
	call(admin, "knowledge", `{"repo":"private/fixture"}`, 200)
	call(admin, "v1/"+plan, asJSON(req), 409)
	readQuote()
	if req.Revision == quote.Revision || files.snapshots != 2 || calls != 0 || len(engine.PlanHistory()) != 0 || engine.Metrics().Spent != 0 {
		t.Fatal("stale or unauthorized call, hidden repository fetch or fee")
	}
	req.Revision = quote.Revision
	paid := asJSON(req)
	var result pilot.PlanResult
	if json.Unmarshal(call(admin, "v1/"+plan, paid, 200), &result) != nil || result.Replayed || len(result.Steps) != 1 || result.Steps[0].Title != "Inspect src/a.go" || result.Cost <= 0 {
		t.Fatal("lost paid result")
	}
	call(admin, plan+"/history", "", 200)
	open(nil)
	for _, raw := range [][]byte{call(admin, plan, paid, 200), call(admin, "v1/"+lookup, asJSON(input), 200)} {
		if !bytes.Contains(raw, []byte(`"replayed":true`)) || !bytes.Contains(raw, []byte("protected-output")) {
			t.Fatal("failed to recover draft")
		}
	}
	open(map[string]string{"other": "protected-output"})
	call(admin, plan, paid, 409)
	call(admin, lookup, asJSON(input), 404)
	cfg.Repos = slices.Clone(cfg.Repos)
	cfg.Repos[0].Paths = []string{"src/a.go", "src/b.go"}
	open(nil)
	call(admin, preview, asJSON(input), 409)
	call(admin, plan, paid, 409)
	call(admin, lookup, asJSON(input), 404)
	if calls != 1 || files.snapshots != 2 || len(engine.PlanHistory()) != 1 || engine.Metrics().Spent != result.Cost {
		t.Fatal("repeat requests caused another read or charge")
	}

	// A text-only draft must remain readable across an ordinary restart,
	// but not after its contents match a newly loaded provider credential.
	input.ContextPaths = nil
	var plain pilot.PlanQuote
	if json.Unmarshal(call(admin, preview, asJSON(input), 200), &plain) != nil || plain.PlanIndexPreview != nil {
		t.Fatal("text-only quote acquired index fields")
	}
	wantCalls = 2
	plainPaid := asJSON(pilot.PlanRequest{PlanInput: input, Key: "fixture-text-planning-key", Confirm: true, Revision: plain.Revision})
	if !bytes.Contains(call(admin, plan, plainPaid, 200), []byte("protected-output")) || calls != 2 {
		t.Fatal("lost text-only draft")
	}
	open(nil)
	for _, raw := range [][]byte{call(admin, lookup, asJSON(input), 200), call(admin, "v1/"+plan, plainPaid, 200)} {
		if !bytes.Contains(raw, []byte(`"replayed":true`)) || !bytes.Contains(raw, []byte("protected-output")) {
			t.Fatal("safe text-only recovery failed")
		}
	}
	spent := engine.Metrics().Spent
	open(map[string]string{"other": "protected-output"})
	call(admin, "v1/"+lookup, asJSON(input), 404)
	call(admin, plan, plainPaid, 409)
	for _, brief := range []agent.GoalBrief{
		{Title: "Plan checkout", Description: "protected-output"},
		{Title: "Review protected-output now"},
	} {
		bad := pilot.PlanInput{Repo: repo, GoalBrief: brief}
		call(admin, preview, asJSON(bad), 409)
		call(admin, "v1/"+plan, asJSON(pilot.PlanRequest{PlanInput: bad, Key: "fixture-blocked-plan-key", Confirm: true, Revision: plain.Revision}), 409)
	}
	call(admin, preview, asJSON(input), 200)
	if calls != 2 || files.snapshots != 2 || len(engine.PlanHistory()) != 2 || engine.Metrics().Spent != spent {
		t.Fatal("blocked text-only requests touched the repository or incurred a fee")
	}
}
