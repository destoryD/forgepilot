package pilot

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestTokenReportPlanningRetention(t *testing.T) {
	root := AdminEntry()
	viewer := AccessEntry{ID: "viewer", Role: "viewer", Scope: "all"}
	scoped := AccessEntry{ID: "scoped", Role: "admin", Scope: "selected", Repositories: []string{"test/project"}}
	// The first two cases return the same number of settled calls. Only
	// the second has filled the retention window, including the active slot.
	for _, tc := range []struct {
		name                    string
		actor                   AccessEntry
		mode                    string
		count                   int
		running, visible, atCap bool
	}{
		{"below", root, "live", planHistoryLimit - 1, false, true, false},
		{"full-running", root, "live", planHistoryLimit, true, true, true},
		{"full-settled", root, "live", planHistoryLimit, false, true, true},
		{"below-running", root, "live", planHistoryLimit - 1, true, true, false},
		{"viewer", viewer, "live", planHistoryLimit, true, false, false},
		{"scoped", scoped, "live", planHistoryLimit, true, false, false},
		{"demo", root, "demo", 0, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plans := make([]planReceipt, tc.count)
			for i := range plans {
				plans[i].Repo = "test/project"
				plans[i].Call = CallRecord{Stage: "goal", Status: "failed", Model: "retained-model"}
			}
			settled := len(plans)
			if tc.running {
				plans[0].Call.Status, plans[0].Call.Model = "running", "active-model"
				settled--
			}
			e := &Engine{db: State{Mode: tc.mode, Plans: plans}}
			view, err := e.StateView(tc.actor, "report", "")
			var fields map[string]json.RawMessage
			if err != nil || json.Unmarshal(view.Body, &fields) != nil {
				t.Fatal("invalid report", err)
			}
			if bytes.Contains(view.Body, []byte("running")) || bytes.Contains(view.Body, []byte("active-model")) {
				t.Fatal("report included an unsettled call")
			}
			flag, present := fields["planning_at_cap"]
			if present != tc.atCap || present && string(flag) != "true" {
				t.Fatalf("unexpected planning_at_cap: %s", flag)
			}
			raw, present := fields["planning_calls"]
			if present != tc.visible {
				t.Fatal("wrong planning scope")
			}
			if tc.visible {
				var records []PlanRecord
				if json.Unmarshal(raw, &records) != nil || len(records) != settled {
					t.Fatal("incorrect number of settled receipts")
				}
			}
		})
	}
}
