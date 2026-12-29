package pilot

import (
	"context"
	"testing"

	"forgepilot/internal/agent"
)

type auditOverageModel struct{ *recorder }

func (a auditOverageModel) Propose(ctx context.Context, req agent.Task) (agent.Proposal, error) {
	p, err := a.recorder.Propose(ctx, req)
	p.Usage.Input = 150000
	return p, err
}

// A model may report more than estimated. Never erase that bill, and do not
// start another paid request after a settled charge exhausted a daily cap.
func TestAuditSettledOverageStopsNextModel(t *testing.T) {
	for _, scope := range []string{"global", "repository"} {
		t.Run(scope, func(t *testing.T) {
			e, f := liveHarness(t)
			e.models = auditOverageModel{f}
			cap := e.cfg.reservation()
			if scope == "global" {
				e.cfg.Budget = cap
			} else {
				e.cfg.Repos[0].DailyUSD = cap
			}
			if err := e.cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			if !e.step(t.Context()) || e.db.Spent <= cap {
				t.Fatal("overage not charged")
			}
			job := e.db.Tasks[0]
			if len(job.Calls) != 1 || len(f.publications) != 0 {
				t.Fatalf("calls=%d publications=%d total=$%.6f cap=$%.6f", len(job.Calls), len(f.publications), e.db.Spent, cap)
			}
		})
	}
}
