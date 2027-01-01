package web

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestGoalRepositoryBasesHTTP(t *testing.T) {
	const checkout, other, disabled = "demo/checkout", "demo/other", "demo/frozen"
	cfg, _ := pilot.ReadConfig("")
	cfg.Data, cfg.Daily = t.TempDir(), 50
	cfg.Disabled = []string{disabled}
	cfg.Repos = append(cfg.Repos,
		pilot.Repo{Name: other, Base: "private/stable", Paths: []string{"src/"}},
		pilot.Repo{Name: disabled, Base: "frozen/base", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	mint := func(role string, repos ...string) string {
		t.Helper()
		token, _, err := e.MintForRepos(role, role, 1, repos)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	op, viewer, approver := mint("operator", checkout), mint("viewer"), mint("approver", checkout)
	h := Handler(e, fixtureRoot)
	get := goalReader(t, h)
	// Force the compact response for the restricted actor too.
	for i := range 21 {
		if _, created, err := e.CreateGoal(pilot.GoalRequest{Repo: checkout, Title: fmt.Sprintf("Plan %d", i),
			Steps: []pilot.GoalStep{{Title: "Build"}}}); err != nil || !created {
			t.Fatal("create fixture", err)
		}
	}
	for _, path := range []string{"goals", "v1/goals", "goals?view=summary", "v1/goals?view=summary"} {
		tag := ""
		for _, tc := range []struct {
			token string
			repos []string
			bases map[string]string
		}{
			{fixtureRoot, []string{checkout, other}, map[string]string{checkout: "main", other: "private/stable"}},
			{op, []string{checkout}, map[string]string{checkout: "main"}},
			{viewer, []string{checkout, other}, map[string]string{checkout: "main", other: "private/stable"}},
			{approver, []string{checkout}, map[string]string{checkout: "main"}},
		} {
			response := get(tc.token, path, tag, 200)
			tag = response.Header().Get("ETag")
			get(tc.token, path, tag, 304)
			raw := response.Body.String()
			var board struct {
				Repositories []string
				Bases        map[string]string `json:"repository_bases"`
			}
			if json.Unmarshal(response.Body.Bytes(), &board) != nil || !slices.Equal(board.Repositories, tc.repos) || !maps.Equal(board.Bases, tc.bases) {
				t.Fatalf("%s returned bases %v for %v", path, board.Bases, board.Repositories)
			}
			if strings.Contains(raw, disabled) || strings.Contains(raw, "frozen/base") ||
				len(tc.repos) == 1 && (strings.Contains(raw, other) || strings.Contains(raw, "private/stable")) {
				t.Fatal("out-of-scope repository or base", path)
			}
			if strings.Contains(path, "summary") != strings.Contains(raw, `"summary":true`) {
				t.Fatal("wrong projection", path)
			}
		}
	}
}

func TestGoalExpectedBaseHTTP(t *testing.T) {
	const checkout, other, base = "demo/checkout", "demo/other", "release/Next"
	for _, path := range []string{"goals", "v1/goals"} {
		t.Run(path, func(t *testing.T) {
			cfg, _ := pilot.ReadConfig("")
			cfg.Data = t.TempDir()
			cfg.Repos = append(cfg.Repos, pilot.Repo{Name: other, Base: "private/stable", Paths: []string{"src/"}})
			open := func() *pilot.Engine {
				t.Helper()
				e, err := pilot.Open(cfg, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			e := open()
			defer func() { e.Close() }()
			op, _, err := e.MintForRepos("checkout", "operator", 1, []string{checkout})
			if err != nil {
				t.Fatal(err)
			}
			old := queueGoal(t, e, checkout, "Existing goal")
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			cfg.Repos[0].Base = base
			e = open()
			h := Handler(e, fixtureRoot)
			var board struct {
				Bases map[string]string `json:"repository_bases"`
			}
			raw := accountHTTP(t, h, op, path+"?view=summary", "", 200)
			if json.Unmarshal([]byte(raw), &board) != nil || board.Bases[checkout] != base || old.Base == base {
				t.Error("new drafts must use the deployed base, not historical goal metadata")
			}
			post := func(token, repo, title string, want int, expected ...any) string {
				t.Helper()
				input := map[string]any{"repo": repo, "title": title, "steps": []pilot.GoalStep{{Title: "Prepare"}}}
				if len(expected) > 0 {
					input["expected_base"] = expected[0]
				}
				raw, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				return accountHTTP(t, h, token, path, string(raw), want)
			}
			before := e.GoalBoard()
			post("", checkout, "Anonymous", 401, base)
			for _, role := range []string{"viewer", "approver"} {
				token, _, err := e.MintToken(role, role, 1)
				if err != nil {
					t.Fatal(err)
				}
				post(token, checkout, "Read only", 403, base)
			}
			if strings.Contains(post(op, other, "Outside", 403, old.Base), "private/stable") {
				t.Fatal("disclosed the excluded branch")
			}
			for _, bad := range []any{"", "  \t", nil, 23, false, []string{base}, map[string]string{"base": base}} {
				post(op, checkout, "Malformed", 400, bad)
			}
			post(op, checkout, "New goal", 409, old.Base)
			post(fixtureRoot, checkout, "New goal", 409, strings.ToLower(base))
			if b := e.GoalBoard(); len(b.Goals) != len(before.Goals) || b.Remaining != before.Remaining || e.Metrics().Tasks["queued"] != len(old.Steps) {
				t.Fatal("a rejected request created work or consumed quota")
			}
			check := func(raw string, created bool) string {
				t.Helper()
				var out struct {
					ID      string
					Created bool
				}
				if json.Unmarshal([]byte(raw), &out) != nil || out.ID == "" || out.Created != created {
					t.Fatal("unexpected creation response", raw)
				}
				return out.ID
			}
			id := check(post(op, checkout, "New goal", 200, base), true)
			if check(post(op, checkout, "New goal", 200), false) != id {
				t.Fatal("branch precondition changed goal identity")
			}
			check(post(fixtureRoot, checkout, "Legacy client", 200), true)
			b := e.GoalBoard()
			if len(b.Goals) != 3 || b.Remaining != before.Remaining-2 || b.Goals[0].Base != base || b.Goals[1].Base != base ||
				b.Goals[2].ID != old.ID || !b.Goals[2].Disabled {
				t.Fatal("incorrect base or quota after creating goals")
			}
		})
	}
}
