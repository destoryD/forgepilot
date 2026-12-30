package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Retained calls, lifetime task totals and the UTC scheduler ledger need
// not agree. Exercise the actual projection after startup recovery and a
// deployment that narrows the original discovery path of an archived task.
func TestReportCostScopeHTTP(t *testing.T) {
	const repo, other = "demo/checkout", "demo/restricted"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://model.invalid/v1", "offline"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{repo, other} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	now := time.Now().UTC()
	yesterday := now.Add(-24 * time.Hour)
	task := &pilot.Task{ID: "1111111111111111", Repo: repo, Base: "main", Branch: "fp/local", Title: "private-task-title",
		Source: "todo", Status: "failed", Attempt: 2, Max: 2, Created: yesterday, Updated: now, Archived: true,
		Files: []string{"src/current.go"}, Cost: 3.75, Calls: []pilot.CallRecord{
			{Time: yesterday, Attempt: 1, Name: "historic-role", Stage: "plan", Provider: "historic-provider", Model: "historic-model",
				Status: "ok", Cost: .75, Duration: 120, Usage: agent.Usage{Input: 80, Output: 20}},
			{Time: now, Attempt: 2, Name: "historic-role", Stage: "plan", Provider: "historic-provider", Model: "historic-model",
				Status: "failed", Cost: .125, Estimated: true},
		}}
	task.PathInfo.Origin = []string{"src/internal/old.go"}
	second := &pilot.Task{ID: "2222222222222222", Repo: other, Base: "main", Branch: "fp/other", Title: "private-task-title",
		Source: "manual", Status: "failed", Max: 1, Attempt: 1, Created: now, Updated: now, Cost: 4,
		Calls: []pilot.CallRecord{{Time: now, Attempt: 1, Stage: "code", Provider: "default", Model: "other-model",
			Status: "failed", Cost: 4, Duration: 60, Usage: agent.Usage{Input: 800, Output: 100}}}}
	type receipt struct {
		pilot.PlanRecord
		Key     string           `json:"key_digest"`
		Request string           `json:"request_digest"`
		Steps   []pilot.GoalStep `json:"steps,omitempty"`
	}
	plan := pilot.CallRecord{Time: now, Name: "规划", Stage: "goal", Provider: "default", Model: "planner-only", Attempt: 1, Status: "running"}
	done := plan
	done.Status, done.Cost, done.Duration = "ok", .25, 81
	done.Usage = agent.Usage{Input: 120, Output: 30, CacheRead: 40}
	done.CacheReadUSD = .0625
	lost := plan
	lost.Status, lost.Cost, lost.Duration = "failed", .125, 999
	// Recovery settles the pending plan at its original estimate exactly once.
	// The successful plan cost less than its quote and includes cache charges.
	state := struct {
		pilot.State
		Receipts []receipt `json:"goal_plans"`
	}{
		State: pilot.State{Mode: "live", Paused: true, Schema: 10, Day: now.Format(time.DateOnly),
			Tasks: []*pilot.Task{task, second}, Spent: 8.5, RepoSpend: map[string]float64{repo: 1.75, other: 4}},
		Receipts: []receipt{
			{pilot.PlanRecord{Repo: repo, Estimate: .5, Call: plan}, strings.Repeat("a", 64), strings.Repeat("b", 64), nil},
			{pilot.PlanRecord{Repo: repo, Estimate: 2, Call: done}, strings.Repeat("c", 64), strings.Repeat("d", 64), []pilot.GoalStep{{Title: "private-draft"}}},
			{pilot.PlanRecord{Repo: repo, Estimate: .125, Estimated: true, Call: lost}, strings.Repeat("e", 64), strings.Repeat("f", 64), nil},
		},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	open := func() (*pilot.Engine, http.Handler) {
		t.Helper()
		e, err := pilot.Open(cfg, webhookClients{}, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("report triggered a sandbox")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return e, Handler(e, fixtureRoot)
	}
	e, h := open()
	defer func() { e.Close() }()
	viewer, _, err := e.MintToken("all repos", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	scoped, _, err := e.MintForRepos("one repo", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	for _, narrow := range []bool{false, true} {
		if narrow {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			cfg.Repos[0].ExcludePaths = []string{"src/internal/"}
			e, h = open()
		}
		// Missing-usage estimates are charges, not latency observations.
		// Only the two measured task calls and one successful plan qualify.
		m := e.Metrics()
		if m.DurationSamples != 3 || math.Abs(m.DurationSeconds-.261) > 1e-12 || m.PlanningEstimatedUSD != .625 || m.TaskEstimatedUSD != .125 {
			t.Fatalf("retained calls: %d samples, %g seconds, planning %g, tasks %g", m.DurationSamples, m.DurationSeconds, m.PlanningEstimatedUSD, m.TaskEstimatedUSD)
		}
		for _, token := range []string{fixtureRoot, viewer, scoped} {
			body := accountHTTP(t, h, token, "state?view=report", "", 200)
			var r struct {
				Day    string
				Spent  float64 `json:"spent_usd"`
				Limits map[string]struct {
					Spent float64 `json:"spent_usd"`
				} `json:"repo_limits"`
				Tasks []pilot.Task
				Plans []pilot.PlanRecord `json:"planning_calls"`
			}
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				t.Fatal(err)
			}
			if r.Day != state.Day && time.Now().UTC().Format(time.DateOnly) != state.Day {
				t.Skip("UTC rollover while testing daily ledgers")
			}
			hidden := []string{"private-task-title", "private-draft", "src/", "key_digest", "request_digest", "budget_usd", "reserved_usd"}
			if token == scoped {
				hidden = append(hidden, other, second.ID, "other-model")
				if r.Spent != 2.25 || len(r.Limits) != 1 || len(r.Tasks) != 1 {
					t.Fatal("scoped ledger must include planning charges for only the granted repository")
				}
			} else if r.Spent != 9 || len(r.Limits) != 2 || r.Limits[other].Spent != 4 || len(r.Tasks) != 2 {
				t.Fatal("global spend must retain unattributed charges and settle the interrupted plan only once")
			}
			if token == fixtureRoot {
				if len(r.Plans) != 3 || r.Plans[0].Repo != repo || !r.Plans[0].Estimated || r.Plans[0].Call.Status != "interrupted" ||
					r.Plans[0].Call.Cost != .5 || r.Plans[0].Call.Duration != 0 || r.Plans[1] != state.Receipts[1].PlanRecord || r.Plans[2] != state.Receipts[2].PlanRecord {
					t.Fatal("incorrect planning estimates, settled charges or duration")
				}
			} else {
				hidden = append(hidden, "planning_calls", "planner-only", "estimate_usd")
			}
			got := r.Tasks[0]
			if r.Day != state.Day || r.Limits[repo].Spent != 2.25 || got.ID != task.ID || !got.Archived ||
				got.Cost != task.Cost || len(got.Calls) != 2 {
				t.Fatal("daily, lifetime or retained amounts lost")
			}
			if narrow {
				hidden = append(hidden, "historic-role", "historic-model", "historic-provider")
			}
			for i, call := range got.Calls {
				if narrow {
					if call.Stage != "" {
						t.Fatal("historical call stage escaped path redaction")
					}
					expected := task.Calls[i]
					call.Name, call.Provider, call.Model, call.Stage = expected.Name, expected.Provider, expected.Model, expected.Stage
				}
				if call != task.Calls[i] {
					t.Fatal("retained usage, cost, status, estimate or duration changed")
				}
			}
			for _, marker := range hidden {
				if strings.Contains(body, marker) {
					t.Fatal("unexpected private report field", marker)
				}
			}
		}
	}
}
