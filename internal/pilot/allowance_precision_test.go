package pilot

import (
	"fmt"
	"math"
	"testing"
)

func TestAllowancePrecisionRoleAdmission(t *testing.T) {
	for _, tc := range []struct {
		name             string
		limit, available float64
		blocked          int
	}{
		{"exact", .72, .06, 0},
		{"one microdollar short", .719999, .059999, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := liveHarness(t)
			applyPolicy(t, e, fmt.Sprintf(`{"workers":4,"agents":{"main":{"daily_usd":%.6f}},"model_routes":[{"source":"issue","main":{"model":"routed","input_per_million_usd":9,"output_per_million_usd":9}}]}`, tc.limit))
			for i := range 3 {
				if err := e.Create("demo/checkout", fmt.Sprintf("manual %d", i), ""); err != nil {
					t.Fatal(err)
				}
			}
			// The Issue reserves .54 and the next two manual tasks reserve
			// .06 each. A fourth .06 can round the total to .7200000000000002
			// if the three holds are summed in arbitrary map iteration order.
			for _, want := range []float64{.54, .06, .06} {
				_, job, ok := e.claim(t.Context())
				if !ok {
					t.Fatal("failed to create in-flight reservation")
				}
				defer e.active[job.ID]()
				if got := e.allowance.claims[job.ID]["主 Agent"].remaining; got != want {
					t.Fatalf("unexpected reservation %.18g, want %.18g", got, want)
				}
			}
			queued := e.db.Tasks[0]
			var first RoleAllowance
			for i := range 128 {
				v := e.AllowanceStatus()
				main := allowanceRow(t, v, "main")
				if v.QueueStatus != "checked" || v.Running != 3 || v.Blocked != tc.blocked || main.Blocked != tc.blocked ||
					main.Spent != 0 || math.Abs(main.Reserved-.66) > 1e-14 || math.Abs(main.Available-tc.available) > 1e-14 {
					t.Fatal("incorrect displayed balance or rejection", v)
				}
				if i > 0 && main != first {
					t.Fatal("role view changed without a ledger mutation", first, main)
				}
				first = main
				// Exercise the real admission path without consuming the job.
				accepted, slot := e.reserveRoles(queued, e.cfg)
				if accepted {
					e.releaseRoles(queued.ID)
				}
				if accepted != (tc.blocked == 0) || accepted && slot != "" || !accepted && slot != "main" {
					t.Fatal("engine disagrees with the displayed balance")
				}
			}
			_, job, ok := e.claim(t.Context())
			if ok {
				defer e.active[job.ID]()
			}
			if ok != (tc.blocked == 0) {
				t.Fatal("unexpected dispatch result")
			}
			last := allowanceRow(t, e.AllowanceStatus(), "main")
			if ok {
				if math.Abs(last.Reserved-.72) > 1e-14 || math.Abs(last.Available) > 1e-14 {
					t.Fatal("exactly funded job left wrong balance", last)
				}
			} else if last != first || queued.Attempt != 0 || len(e.allowance.claims) != 3 {
				t.Fatal("real excess changed the ledger or consumed an attempt", last)
			}
		})
	}
}
