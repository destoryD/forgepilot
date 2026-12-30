package pilot

import (
	"context"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

type primaryUsageModel struct {
	*recorder
	input     int
	transient bool
}

func (m primaryUsageModel) Propose(ctx context.Context, req agent.Task) (agent.Proposal, error) {
	p, err := m.recorder.Propose(ctx, req)
	p.Usage.Input = m.input
	if m.transient {
		return p, context.DeadlineExceeded
	}
	return p, err
}

// A successful primary may cost more than its own estimate. The unused
// fallback can cover that overage, but the reviewer must remain funded.
func TestReservationReleaseBeforeReview(t *testing.T) {
	for _, scope := range []string{"global", "repository"} {
		for _, tc := range []struct {
			name      string
			input     int
			transient bool
			review    bool
		}{
			{"covered", 61000, false, true},
			{"exact", 120000, false, true},
			{"insufficient", 121000, false, false},
			{"unfunded-failover", 61000, true, false},
		} {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				e, f := liveHarness(t)
				e.models = primaryUsageModel{f, tc.input, tc.transient}
				e.cfg.Team = &AgentTeam{Main: agent.Profile{Fallback: &agent.Fallback{Model: "backup"}}}
				cap := e.cfg.reservation()
				if scope == "global" {
					e.cfg.Budget = cap
				} else {
					e.cfg.Repos[0].DailyUSD = cap
				}
				if err := e.cfg.Validate(); err != nil {
					t.Fatal(err)
				}
				job := e.db.Tasks[0]
				job.Max = 1
				if !e.step(t.Context()) {
					t.Fatal("failed to claim a funded task")
				}
				cost := float64(tc.input) / 1e6
				if tc.review {
					if len(job.Calls) != 2 || job.Calls[1].Stage != "review" || len(f.publications) != 1 {
						t.Fatalf("unused backup blocked review: cap=%g calls=%d error=%s", cap, len(job.Calls), job.Error)
					}
					cost += .00005
				} else if len(job.Calls) != 1 || len(f.publications) != 0 || !strings.Contains(job.Error, "预算") {
					t.Fatalf("expected budget stop before review, got %s", job.Error)
				}
				checkCallSpend(t, cost, job.Cost, e.db.Spent, e.db.RepoSpend[job.Repo])
				checkCallSpend(t, 0, e.reserved, job.reservation)
			})
		}
	}
}

// Keep one worker's complete reservation and a concurrent advisor's fallback
// live while the planner settles a success. A release belongs to one role.
func TestReservationReleaseParallelFailover(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{
		"planner":{"enabled":true,"fallback":{"model":"backup","input_per_million_usd":2}},
		"specialists":[{"name":"Advisor","stage":"plan","enabled":true,"parallel":true,
			"fallback":{"model":"backup","input_per_million_usd":3}}]
	}}`)
	e.cfg.Workers = 2
	if err := e.Create(e.cfg.Repos[0].Name, "second", ""); err != nil {
		t.Fatal(err)
	}
	ctx, job := callJob(t, e)
	_, other := callJob(t, e)
	path := job.dispatch.route(false)
	planner, advisor := path.before[0], path.before[1]
	backup := advisor.fallback().callEstimate()
	later := path.writer.estimate() + path.after[0].estimate()
	otherCost := other.reservation
	check := func(want, advisorHold float64) {
		t.Helper()
		e.mu.Lock()
		defer e.mu.Unlock()
		checkCallSpend(t, want, e.find(job.ID).reservation)
		checkCallSpend(t, otherCost, e.find(other.ID).reservation)
		checkCallSpend(t, want+otherCost, e.reserved, e.currentRepoLoad()[job.Repo].Reserved)
		checkCallSpend(t, advisorHold, e.allowance.claims[job.ID][advisor.name].remaining)
	}
	inBackup, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		first := true
		done <- e.invoke(ctx, job, advisor, func(Models) (agent.Usage, error) {
			if first {
				first = false
				return agent.Usage{Input: 100}, context.DeadlineExceeded
			}
			close(inBackup)
			select {
			case <-release:
				return agent.Usage{Input: 10}, nil
			case <-ctx.Done():
				return agent.Usage{}, ctx.Err()
			}
		})
	}()
	select {
	case <-inBackup:
	case err := <-done:
		t.Fatalf("advisor did not switch to backup: %v", err)
	}
	defer func() {
		if release != nil {
			close(release)
			<-done
		}
	}()
	check(later+planner.estimate()+backup, backup)
	err := e.invoke(ctx, job, planner, func(Models) (agent.Usage, error) {
		return agent.Usage{Input: 20}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	check(later+backup, backup)
	close(release)
	err = <-done
	release = nil
	if err != nil {
		t.Fatal(err)
	}
	check(later, 0)
	checkCallSpend(t, .00002, e.db.RoleSpend["planner"])
	checkCallSpend(t, .00013, e.db.RoleSpend["specialist:1"])
	checkCallSpend(t, .00015, e.db.Spent, e.db.RepoSpend[job.Repo], e.find(job.ID).Cost)
}
