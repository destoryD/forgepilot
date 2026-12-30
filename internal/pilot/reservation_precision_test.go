package pilot

import (
	"context"
	"fmt"
	"testing"

	"forgepilot/internal/agent"
)

func TestReservationPrecisionAfterRollover(t *testing.T) {
	e, _ := liveHarness(t)
	const cap = 14.4256 // 4 * (.12 writer + 3.4864 reviewer)
	e.cfg.Workers, e.cfg.Budget, e.cfg.Approval = 4, cap, true
	e.cfg.Team = &AgentTeam{
		Main:     agent.Profile{InputPrice: 2, OutputPrice: 2},
		Reviewer: agent.Profile{InputPrice: 50, OutputPrice: 50},
	}
	if err := e.cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if err := e.Create(e.cfg.Repos[0].Name, fmt.Sprintf("task %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	var subs [4]context.Context
	var jobs [4]Task
	for i := range jobs {
		var ok bool
		subs[i], jobs[i], ok = e.claim(t.Context())
		if !ok {
			t.Fatalf("initial claim %d", i)
		}
		t.Cleanup(e.active[jobs[i].ID])
	}
	for i := range 2 {
		e.work(t.Context(), subs[i], jobs[i])
		if got := e.find(jobs[i].ID); len(got.Calls) != 2 {
			t.Fatal(got.Status, got.Error, got.Calls)
		}
	}
	e.db.Day = "2000-01-01"
	check := func() {
		t.Helper()
		v := e.AllowanceStatus()
		roles := allowanceRow(t, v, "main").Reserved + allowanceRow(t, v, "reviewer").Reserved
		if v.Spent != 0 || v.Reserved != roles {
			t.Fatalf("new UTC day held=%.18g role total=%.18g spent=%.18g", v.Reserved, roles, v.Spent)
		}
	}
	check()
	for i := range 2 {
		if i == 1 {
			e.cfg.Budget = cap - .000001
			if _, _, ok := e.claim(t.Context()); ok {
				t.Fatal("accepted a real excess")
			}
			e.cfg.Budget = cap
		}
		_, job, ok := e.claim(t.Context())
		if !ok {
			t.Fatalf("UTC refill %d rejected: held=%.18g role total=%.18g repo=%.18g", i, e.reserved, e.dailyCommitted("main")+e.dailyCommitted("reviewer"), e.currentRepoLoad()[jobs[0].Repo].Reserved)
		}
		t.Cleanup(e.active[job.ID])
		check()
	}
}

func TestReservationPrecisionFullRepository(t *testing.T) {
	e, _ := liveHarness(t)
	const cap = 1.556736 // 12 * (.06 writer + .069728 reviewer)
	e.cfg.Workers, e.cfg.Budget = 12, cap
	e.cfg.Repos[0].DailyUSD = cap
	if err := e.cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for i := range 11 {
		if err := e.Create(e.cfg.Repos[0].Name, fmt.Sprintf("task %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 12 {
		if i == 11 {
			e.cfg.Repos[0].DailyUSD = cap - .000001
			if _, _, ok := e.claim(t.Context()); ok {
				t.Fatal("accepted a real repository excess")
			}
			e.cfg.Repos[0].DailyUSD = cap
		}
		_, job, ok := e.claim(t.Context())
		if !ok {
			t.Fatalf("claim %d rejected: held=%.18g repo=%.18g", i+1, e.reserved, e.currentRepoLoad()[e.cfg.Repos[0].Name].Reserved)
		}
		t.Cleanup(e.active[job.ID])
	}
}
