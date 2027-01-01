package web

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

type exactLookupModel struct {
	quoteWindowModel
	invalidDraft bool
}

func (m *exactLookupModel) Decompose(ctx context.Context, brief agent.GoalBrief) (agent.GoalDraft, error) {
	draft, err := m.quoteWindowModel.Decompose(ctx, brief)
	if m.invalidDraft {
		draft.Steps = nil // A metered call without a usable draft.
	}
	return draft, err
}

func TestPlanExactLookupHTTP(t *testing.T) {
	const first, second, failed = "local-exact-plan-first", "local-exact-plan-second", "local-exact-plan-failed"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "planner", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true}}
	for _, repo := range []string{"demo/checkout", "different/input"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	model := &exactLookupModel{}
	open := func() *pilot.Engine {
		t.Helper()
		e, err := pilot.Open(cfg, model, model, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("receipt lookup invoked a sandbox")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	defer func() { e.Close() }()
	h := Handler(e, fixtureRoot)
	delegates := []string{}
	for _, role := range []string{"viewer", "approver", "operator"} {
		token, _, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		delegates = append(delegates, token)
	}
	body := func(key string) map[string]any {
		in := map[string]any{"repo": "demo/checkout", "title": "private-brief", "description": "private-goal-details"}
		if key != "" {
			in["idempotency_key"] = key
		}
		return in
	}
	post := func(token, path string, input map[string]any, status int, dest any) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		reply := accountHTTP(t, h, token, path, string(raw), status)
		for _, hidden := range []string{first, second, failed, "private-brief", "private-goal-details", "key_digest", "request_digest"} {
			if strings.Contains(reply, hidden) {
				t.Fatal("private receipt field in response", path)
			}
		}
		if status != 200 && strings.Contains(reply, "draft-") {
			t.Fatal("draft disclosed in error", path)
		}
		if dest != nil && json.Unmarshal([]byte(reply), dest) != nil {
			t.Fatal("invalid response", path)
		}
	}
	const base, versioned = "goals/plan", "v1/goals/plan"
	// Three distinct authorizations for exactly the same brief. The most
	// recent success must not replace an older or failed key's result.
	for i, key := range []string{first, second, failed} {
		path := []string{base, versioned, base}[i]
		var quote struct {
			Revision string
			Window   string `json:"receipt_window"`
		}
		post(fixtureRoot, path+"/preview", body(""), 200, &quote)
		if len(quote.Window) != 64 || strings.Trim(quote.Window, "0123456789abcdef") != "" {
			t.Errorf("%s missing a valid receipt window", path)
		}
		request := body(key)
		request["confirm"], request["revision"] = true, quote.Revision
		model.invalidDraft = key == failed
		if model.invalidDraft {
			post(fixtureRoot, path, request, 409, nil)
		} else {
			var draft pilot.PlanResult
			post(fixtureRoot, path, request, 200, &draft)
			if draft.Replayed || len(draft.Steps) != 1 {
				t.Fatal("expected a fresh authorization", path)
			}
		}
	}
	if model.calls != 3 || len(e.PlanHistory()) != 3 {
		t.Fatal("expected two successful and one failed receipt")
	}
	for _, path := range []string{base, versioned} {
		if path == versioned {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = open()
			h = Handler(e, fixtureRoot)
		}
		tag, _ := e.Changes()
		history := e.PlanHistory()
		_, audit := e.AccessList()
		replay := path + "/replay"
		post("", replay, body(first), 401, nil)
		for _, token := range delegates {
			post(token, replay, body(first), 403, nil)
		}
		post(fixtureRoot, replay, body(""), 400, nil)
		for _, key := range []any{"", nil, 12, "short", "invalid receipt key", strings.Repeat("z", 81)} {
			in := body(first)
			in["idempotency_key"] = key
			post(fixtureRoot, replay, in, 400, nil)
		}
		for field, value := range map[string]any{
			"confirm": true, "context_confirmed": false,
			"revision": strings.Repeat("a", 64), "receipt_window": strings.Repeat("b", 64),
		} {
			in := body(first)
			in[field] = value
			post(fixtureRoot, replay, in, 400, nil)
		}
		post(fixtureRoot, replay, body("local-exact-plan-never-seen"), 404, nil)
		post(fixtureRoot, replay, body(failed), 404, nil)
		for _, field := range []string{"title", "description", "repo"} {
			in := body(first)
			in[field] = "different/input"
			post(fixtureRoot, replay, in, 404, nil)
		}
		withFiles := body(first)
		withFiles["context_paths"] = []string{"src/x.go"}
		post(fixtureRoot, replay, withFiles, 404, nil)
		for _, tc := range []struct{ endpoint, key, want string }{
			{path + "/lookup", "", "draft-2"},
			{replay, first, "draft-1"},
			{replay, second, "draft-2"},
			{replay, first, "draft-1"},
		} {
			var result pilot.PlanResult
			post(fixtureRoot, tc.endpoint, body(tc.key), 200, &result)
			if !result.Replayed || result.Cost != .00015 || len(result.Steps) != 1 || result.Steps[0].Title != tc.want {
				t.Fatalf("%s did not recover %s", tc.endpoint, tc.want)
			}
		}
		after, _ := e.Changes()
		_, events := e.AccessList()
		if model.calls != 3 || after != tag || !slices.Equal(audit, events) || !slices.Equal(history, e.PlanHistory()) {
			t.Fatal("lookup generated a new draft or mutated the receipt ledger", path)
		}
	}
}
