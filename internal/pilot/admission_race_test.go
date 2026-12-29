package pilot

import (
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

// Exercise a legal interleaving without relying on timing or the Go scheduler.
func TestBudgetAfterSeatBeforeIntent(t *testing.T) {
	for _, scope := range []string{"global", "repo", "role"} {
		t.Run(scope, func(t *testing.T) {
			e, _ := liveHarness(t)
			e.cfg.Workers = 2
			budget := 2 * e.cfg.reservation()
			switch scope {
			case "global":
				e.cfg.Budget = budget
			case "repo":
				e.cfg.Repos[0].DailyUSD = budget
			case "role":
				budget = 2 * e.cfg.route(false).writer.callEstimate()
				e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: budget}}
			}
			if err := e.cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			if err := e.Create(e.cfg.Repos[0].Name, "second", ""); err != nil {
				t.Fatal(err)
			}
			ctx, job := callJob(t, e)
			otherCtx, other := callJob(t, e)
			writer := job.dispatch.route(false).writer
			release, err := e.acquireModel(ctx, job, writer)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if err = e.invoke(otherCtx, other, writer, func(Models) (agent.Usage, error) { return agent.Usage{Input: 500000}, nil }); err != nil {
				t.Fatal(err)
			}
			if e.db.Spent <= budget {
				t.Fatal("incorrect test setup")
			}
			if _, err = e.clientFor(*job.dispatch, writer.profile); err != nil {
				t.Fatal(err)
			}
			rec := CallRecord{Attempt: job.Attempt, Name: writer.name, Stage: writer.stage, Provider: "default", Model: writer.profile.Model}
			_, err = e.beginCall(ctx, job, "running", "new request", rec, writer)
			if err == nil || !strings.Contains(err.Error(), "预算") || len(e.db.Inflight) != 0 {
				t.Errorf("dispatched despite overage: spent=%v budget=%v pending=%d", e.db.Spent, budget, len(e.db.Inflight))
			}
		})
	}
}
