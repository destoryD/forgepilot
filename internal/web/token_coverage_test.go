package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func openTokenHistoryEngine(t *testing.T, cfg pilot.Config, tr goalPlanTransport) *pilot.Engine {
	t.Helper()
	client := &agent.Client{APIKey: "fixture-key", HTTPClient: &http.Client{Transport: tr}}
	e, err := pilot.Open(cfg, struct{ pilot.Forge }{}, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("token history fixture started a job")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestTokenHistoryCostWithoutUsageHTTP(t *testing.T) {
	const repo = "demo/checkout"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "writer", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 2
	cfg.Team = &pilot.AgentTeam{Planner: pilot.OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "planner"}}}
	cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}

	// An existing successful call can have a zero ledger cost. Its tokens
	// remain visible and must not be repriced using the current model rates.
	at := time.Now().UTC().AddDate(0, 0, -1)
	task := &pilot.Task{ID: "1111111111111111", Repo: repo, Base: "main", Branch: "fp/test", Title: "saved work",
		Source: "manual", Status: "merged", Attempt: 1, Max: 1, Archived: true, Created: at, Updated: at,
		Calls: []pilot.CallRecord{{Time: at, Attempt: 1, Stage: "code", Status: "ok", Provider: "default",
			Model: "writer", Usage: agent.Usage{Input: 16, Output: 3}}}}
	raw, err := json.Marshal(pilot.State{Mode: "live", Schema: 10, Tasks: []*pilot.Task{task}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	sends := 0
	tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		sends++
		if sends != 1 || r.Method != http.MethodPost || r.URL.String() != cfg.Endpoint+"/chat/completions" {
			t.Fatal("unexpected planning dispatch")
		}
		// No receipt or token counters are available on this failure.
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	})
	e := openTokenHistoryEngine(t, cfg, tr)
	reader, _, err := e.MintForRepos("checkout", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	input := pilot.PlanInput{Repo: repo, GoalBrief: agent.GoalBrief{Title: "verify"}}
	q, err := e.PreviewPlan(input)
	if err != nil || q.Estimate <= 0 {
		t.Fatal("missing estimate", err)
	}
	req := pilot.PlanRequest{PlanInput: input, Revision: q.Revision, Key: "missing-usage-plan", Confirm: true}
	for pass, endpoint := range []string{"tokens/history", "v1/tokens/history"} {
		if pass == 1 {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = openTokenHistoryEngine(t, cfg, tr)
		}
		if _, err := e.DecomposeGoal(t.Context(), req); err == nil || sends != 1 {
			t.Fatal("accepted or replayed an uncertain result")
		}
		ledger := e.PlanHistory()
		if len(ledger) != 1 || !ledger[0].Estimated || ledger[0].Call.Status != "failed" ||
			ledger[0].Call.Usage != (agent.Usage{}) || ledger[0].Call.Cost != q.Estimate {
			t.Fatal("unexpected planning ledger", ledger)
		}
		get := goalReader(t, Handler(e, fixtureRoot))
		// A scoped reader sees the successful free call, never the admin's
		// planning charge. Re-reading the totals must not count either twice.
		for _, token := range []string{fixtureRoot, reader, fixtureRoot} {
			var history struct {
				Planning, Partial bool
				Rows              []struct {
					Repo, Kind                                                 string
					Calls, Missing, Estimated, Failed, Archived, Input, Output int
					Cost                                                       *float64 `json:"cost_usd"`
				}
			}
			body := get(token, endpoint, "", 200).Body.Bytes()
			admin := token == fixtureRoot
			if json.Unmarshal(body, &history) != nil || bytes.Contains(body, []byte("archived_usage")) || history.Partial || history.Planning != admin ||
				admin && len(history.Rows) != 2 || !admin && len(history.Rows) != 1 {
				t.Fatalf("invalid history %s", body)
			}
			free := history.Rows[0]
			if free.Repo != repo || free.Kind != "task" || free.Calls != 1 || free.Input != 16 || free.Output != 3 ||
				free.Missing+free.Estimated+free.Failed+free.Archived != 0 || free.Cost == nil || *free.Cost != 0 {
				t.Fatalf("repriced or lost the successful call: %s", body)
			}
			if admin {
				paid := history.Rows[1]
				if paid.Repo != repo || paid.Kind != "planning" || paid.Calls != 1 || paid.Missing != 1 || paid.Estimated != 1 ||
					paid.Failed != 1 || paid.Input+paid.Output+paid.Archived != 0 || paid.Cost == nil || *paid.Cost != ledger[0].Call.Cost {
					t.Fatalf("history diverged from the planning ledger: %s", body)
				}
			}
		}
	}
}

func TestTokenHistoryMixedCacheCoverageHTTP(t *testing.T) {
	const repo, other = "demo/checkout", "demo/other"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "writer", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{repo, other} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	// Historical token totals cannot tell how many calls reported a split.
	// Only two of the three retained calls are metered, one with a real zero.
	day := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	state := strings.ReplaceAll(`{
		"schema_version":10,"mode":"live","paused":true,"day":"DAY",
		"token_archive":{"rows":[
			{"day":"DAY","repo":"demo/checkout","kind":"planning","calls":2,"missing":0,"estimated":0,"failed":0,
			 "input":20,"output":2,"read":0,"write":0,"cost_usd":0.125,"cache_coverage":{"known":2,"reported":0}},
			{"day":"DAY","repo":"demo/checkout","kind":"task","calls":4,"missing":1,"estimated":1,"failed":1,
			 "input":100,"output":12,"read":20,"write":3,"cost_usd":0.25},
			{"day":"DAY","repo":"demo/other","kind":"task","calls":2,"missing":0,"estimated":0,"failed":0,
			 "input":20,"output":4,"read":3,"write":0,"cost_usd":0.125}
		]},
		"tasks":[{"id":"1111111111111111","repo":"demo/checkout","base":"main","branch":"fp/test",
			"title":"private task","source":"manual","status":"failed","attempt":1,"max_attempts":1,
			"created_at":"DAYT01:00:00Z","updated_at":"DAYT02:00:00Z","archived":true,"cost_usd":0.25,
			"agent_calls":[
				{"time":"DAYT01:01:00Z","attempt":1,"stage":"plan","status":"ok","cost_usd":0.125,
				 "usage":{"prompt_tokens":10,"completion_tokens":2,"cache_read_tokens":0}},
				{"time":"DAYT01:02:00Z","attempt":1,"stage":"code","status":"failed","cost_usd":0.125,"estimated":true,
				 "usage":{"prompt_tokens":4,"completion_tokens":1}},
				{"time":"DAYT01:03:00Z","attempt":1,"stage":"review","status":"failed","cost_usd":0,
				 "usage":{"prompt_tokens":0,"completion_tokens":0}}
			]}] }`, "DAY", day)
	path := filepath.Join(cfg.Data, "live.json")
	if err := os.WriteFile(path, []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	tr := goalPlanTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("reading history contacted a model")
		return nil, nil
	})
	e := openTokenHistoryEngine(t, cfg, tr)
	reader, grant, err := e.MintForRepos("checkout", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	outside, _, err := e.MintForRepos("other", "viewer", 1, []string{other})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Day, Repo, Kind                                                         string
		Calls, Missing, Estimated, Failed, Archived, Input, Output, Read, Write int
		Cost                                                                    float64            `json:"cost_usd"`
		ArchivedUsage                                                           map[string]float64 `json:"archived_usage"`
		Coverage                                                                map[string]int     `json:"cache_coverage"`
	}
	planning := row{Day: day, Repo: repo, Kind: "planning", Calls: 2, Archived: 2, Input: 20, Output: 2, Cost: .125,
		ArchivedUsage: map[string]float64{"input": 20, "output": 2, "cost_usd": .125},
		Coverage:      map[string]int{"known": 2, "reported": 0}}
	// Of the five metered calls, three archived ones still have unknown coverage.
	mixed := row{Day: day, Repo: repo, Kind: "task", Calls: 7, Missing: 2, Estimated: 2, Failed: 3, Archived: 4,
		Input: 114, Output: 15, Read: 20, Write: 3, Cost: .5, Coverage: map[string]int{"known": 2, "reported": 1},
		ArchivedUsage: map[string]float64{"input": 100, "output": 12, "cost_usd": .25}}
	legacy := row{Day: day, Repo: other, Kind: "task", Calls: 2, Archived: 2, Input: 20, Output: 4, Read: 3, Cost: .125,
		ArchivedUsage: map[string]float64{"input": 20, "output": 4, "cost_usd": .125}}
	for pass, endpoint := range []string{"tokens/history", "v1/tokens/history"} {
		if pass == 1 {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = openTokenHistoryEngine(t, cfg, tr)
		}
		get := goalReader(t, Handler(e, fixtureRoot))
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		check := func(token, prior string, want ...row) string {
			t.Helper()
			reply := get(token, endpoint, prior, 200)
			tag := reply.Header().Get("ETag")
			get(token, endpoint, tag, 304)
			again := get(token, endpoint, "", 200)
			var got struct {
				View, Mode        string
				Planning, Partial bool
				Rows              []row
			}
			raw := reply.Body.Bytes()
			if !bytes.Equal(raw, again.Body.Bytes()) || again.Header().Get("ETag") != tag ||
				json.Unmarshal(raw, &got) != nil || got.View != "token_history" || got.Mode != "live" ||
				got.Partial || got.Planning != (token == fixtureRoot) || !reflect.DeepEqual(got.Rows, want) ||
				bytes.Contains(raw, []byte("private task")) || token == outside && bytes.Contains(raw, []byte("cache_coverage")) {
				t.Fatalf("unexpected history on pass %d: %s", pass, raw)
			}
			return tag
		}
		adminTag := check(fixtureRoot, "", planning, mixed, legacy)
		readerTag := check(reader, adminTag, mixed)
		check(outside, readerTag, legacy)
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("GET changed the durable ledger", err)
		}
		if pass == 0 {
			// Persist a separate update so an accidental in-memory merge
			// into the archive would be counted twice on the next open.
			if _, _, err := e.MintToken("another", "viewer", 1); err != nil {
				t.Fatal(err)
			}
			check(reader, readerTag, mixed)
		} else {
			if err := e.RevokeToken(grant.ID); err != nil {
				t.Fatal(err)
			}
			get(reader, endpoint, readerTag, 401)
		}
	}
}
