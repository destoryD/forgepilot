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
	open := func() *pilot.Engine {
		t.Helper()
		tr := goalPlanTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("reading history contacted a model")
			return nil, nil
		})
		client := &agent.Client{APIKey: "fixture-key", HTTPClient: &http.Client{Transport: tr}}
		e, err := pilot.Open(cfg, struct{ pilot.Forge }{}, client, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("reading history started a job")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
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
		Cost                                                                    float64        `json:"cost_usd"`
		Coverage                                                                map[string]int `json:"cache_coverage"`
	}
	planning := row{Day: day, Repo: repo, Kind: "planning", Calls: 2, Archived: 2, Input: 20, Output: 2, Cost: .125,
		Coverage: map[string]int{"known": 2, "reported": 0}}
	// Of the five metered calls, three archived ones still have unknown coverage.
	mixed := row{Day: day, Repo: repo, Kind: "task", Calls: 7, Missing: 2, Estimated: 2, Failed: 3, Archived: 4,
		Input: 114, Output: 15, Read: 20, Write: 3, Cost: .5, Coverage: map[string]int{"known": 2, "reported": 1}}
	legacy := row{Day: day, Repo: other, Kind: "task", Calls: 2, Archived: 2, Input: 20, Output: 4, Read: 3, Cost: .125}
	for pass, endpoint := range []string{"tokens/history", "v1/tokens/history"} {
		if pass == 1 {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = open()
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
