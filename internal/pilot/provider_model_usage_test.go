package pilot

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"testing"

	"forgepilot/internal/agent"
)

func TestProviderBoundModelUsage(t *testing.T) {
	e := providerEngine(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("reading usage must not make a request")
		return nil, nil
	})
	e.cfg.Model, e.cfg.Reviewer = "main", "main"
	e.cfg.Team = &AgentTeam{
		Main:    agent.Profile{Model: "main", Fallback: &agent.Fallback{Model: "Main"}},
		Planner: OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "main"}},
	}
	var empty agent.Usage
	if err := json.Unmarshal([]byte(`{"prompt_tokens":20,"completion_tokens":5,"cache_read_tokens":0}`), &empty); err != nil {
		t.Fatal(err)
	}
	c := CallRecord{Status: "ok", Model: "main", Provider: "default", Usage: empty, Duration: 20, Cost: .01}
	failed := c
	failed.Status, failed.Duration, failed.Usage = "failed", 120, agent.Usage{Input: 10, Output: 2}
	backup := c
	backup.Model, backup.Fallback, backup.Usage = "Main", true, agent.Usage{Input: 30, CacheRead: 12, CacheWrite: 4}
	backup.CacheReadUSD, backup.CacheWriteUSD = .004, .001
	removed := c
	removed.Model = "private-retired"
	unknown := c
	unknown.Model, unknown.Usage, unknown.Estimated = "", agent.Usage{}, true
	sim := c
	sim.Status = "simulated"
	e.db.Tasks = []*Task{{Archived: true, Calls: []CallRecord{c, failed, backup, removed, unknown, sim}}}
	e.db.Plans = []planReceipt{
		{PlanRecord: PlanRecord{Call: c, Estimated: true}},
		{PlanRecord: PlanRecord{Call: CallRecord{Provider: "default", Model: "Main", Status: "running"}}},
	}
	before := digest(e.db)
	view := e.ProviderOverview()
	requirePrivateOverview(t, view)
	all, models := view.Providers[0].Usage, view.Providers[0].ModelUsage
	if all.Calls != 6 || all.UsageCalls != 5 || all.CacheReportedCalls != 4 || all.Input != 100 || all.Output != 17 ||
		all.PlanningCalls != 1 || all.Errors != 1 || all.Estimated != 2 || all.DurationSamples != 5 ||
		all.P95 != 120 || math.Abs(all.Cost-.06) > 1e-12 {
		t.Fatalf("model breakdown changed totals %+v", all)
	}
	if len(models) != 3 || models[0].Model != "main" || models[1].Model != "Main" || models[2].Model != "" {
		t.Fatalf("unexpected model groups %+v", models)
	}
	a, b, old := models[0].Usage, models[1].Usage, models[2].Usage
	if a.Calls != 3 || a.UsageCalls != 3 || a.CacheReportedCalls != 2 || a.CacheRead != 0 || a.CacheWrite != 0 ||
		a.P50 != 20 || a.P95 != 120 || a.Estimated != 1 || a.Errors != 1 || a.PlanningCalls != 1 ||
		b.Calls != 1 || b.CacheReportedCalls != 1 || b.CacheRead != 12 || b.CacheWrite != 4 || b.CacheReadUSD != .004 || b.CacheWriteUSD != .001 ||
		old.Calls != 2 || old.UsageCalls != 1 || old.CacheReportedCalls != 1 || old.Estimated != 1 {
		t.Fatal("wrong call or latency assignment", models)
	}
	if digest(e.db) != before || digest(e.ProviderOverview()) != digest(view) {
		t.Fatal("read mutated state or generated unstable output")
	}
	// Changed bindings can only reduce the historical names returned.
	e.cfg.Team.Main.Fallback = nil
	updated := e.ProviderOverview().Providers[0]
	if updated.Usage != all || len(updated.ModelUsage) != 2 || updated.ModelUsage[1].Model != "" || updated.ModelUsage[1].Usage.Calls != 3 {
		t.Fatal("stale model after reconfiguration", updated.ModelUsage)
	}
}

func TestProviderModelChargeSums(t *testing.T) {
	// Splitting after a long run must copy the accumulated correction to
	// the original group as well as continuing the whole-provider sum.
	for _, split := range []int{1, 450, 901, 903} {
		p := ProviderSummary{Bindings: []ProviderBinding{{Model: "main"}, {Model: "other"}}}
		r := newProviderRollup(&p)
		c := CallRecord{Model: "main", Status: "ok", Cost: .1000005, CacheReadUSD: .0112345, CacheWriteUSD: .0287655,
			Usage: agent.Usage{Input: 18001, Output: 1583, CacheRead: 2000, CacheWrite: 5000}}
		for i := range 903 {
			if i == split {
				c.Model = "other"
			}
			r.add(&c, false, false)
		}
		r.fill(&p)
		check := func(u ProviderUsage, n int) {
			t.Helper()
			if u.Calls != n || u.Cost != float64(n)*c.Cost || u.CacheReadUSD != float64(n)*c.CacheReadUSD ||
				u.CacheWriteUSD != float64(n)*c.CacheWriteUSD {
				t.Fatalf("split after %d, expected %d charges, got %+v", split, n, u)
			}
		}
		check(p.Usage, 903)
		want := map[string]int{"main": split}
		if split < 903 {
			want["other"] = 903 - split
		}
		for _, group := range p.ModelUsage {
			check(group.Usage, want[group.Model])
			delete(want, group.Model)
		}
		if len(want) > 0 {
			t.Fatal("missing model costs", want)
		}
	}
}

func TestProviderModelLatencyTransitions(t *testing.T) {
	// Vary the point at which a second model appears. A recovered placeholder
	// or an ignored record can be the first entry in that group.
	for _, count := range []int{0, 1, 2, 19, 20, 21, 50, 100, 500} {
		p := ProviderSummary{Bindings: []ProviderBinding{{Model: "a"}, {Model: "b"}}}
		r := newProviderRollup(&p)
		latency := make(map[string][]int64)
		for i := range 500 {
			model := "a"
			if i >= count {
				model = []string{"b", "", "a"}[i%3]
			}
			c := CallRecord{Model: model, Status: "ok", Duration: int64((i * 29) % 61)}
			switch {
			case i%17 == 0:
				c.Status = "running"
			case i%11 == 0:
				c.Status = "interrupted"
			default:
				latency[model] = append(latency[model], c.Duration)
				latency["all"] = append(latency["all"], c.Duration)
			}
			r.add(&c, false, c.Status == "interrupted")
		}
		r.fill(&p)
		check := func(model string, usage ProviderUsage) {
			t.Helper()
			values := latency[model]
			slices.Sort(values)
			n := len(values)
			if n == 0 || usage.DurationSamples != n || usage.P50 != values[(n-1)/2] || usage.P95 != values[(95*n+99)/100-1] {
				t.Fatalf("split after %d, model %q: unexpected latency %+v", count, model, usage)
			}
			delete(latency, model)
		}
		check("all", p.Usage)
		for _, row := range p.ModelUsage {
			check(row.Model, row.Usage)
		}
		if len(latency) != 0 {
			t.Fatal("model samples lost")
		}
	}
}

func TestProviderModelUsageBoundAndHidden(t *testing.T) {
	p := ProviderSummary{Bindings: []ProviderBinding{{Model: "b"}, {Model: "a"}, {Model: "a"}, {Model: hiddenProviderLabel}}}
	r := newProviderRollup(&p)
	for _, name := range []string{"b", "a", hiddenProviderLabel} {
		r.add(&CallRecord{Model: name, Status: "ok"}, false, false)
	}
	for i := range 10000 {
		r.add(&CallRecord{Model: fmt.Sprintf("private-model-%d", i), Status: "interrupted"}, false, true)
	}
	r.fill(&p)
	if len(r.models) != 3 || len(p.ModelUsage) != 3 || p.ModelUsage[0].Model != "a" || p.ModelUsage[1].Model != "b" ||
		p.ModelUsage[2].Usage.Calls != 10001 || p.ModelUsage[2].Usage.Errors != 10000 || p.ModelUsage[2].Usage.DurationSamples != 1 {
		t.Fatal("unexpected historical group", p.ModelUsage)
	}
	requirePrivateOverview(t, p)
	blocked := ProviderSummary{CheckBlocked: true, Bindings: p.Bindings}
	r = newProviderRollup(&blocked)
	r.add(&CallRecord{Model: "a", Status: "failed"}, false, false)
	r.fill(&blocked)
	if blocked.Usage.Calls != 1 || len(blocked.ModelUsage) != 0 {
		t.Fatal("hidden provider should only have overall totals")
	}
}
