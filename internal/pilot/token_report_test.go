package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func reportDelegate(t *testing.T, e *Engine, role string, repositories ...string) AccessEntry {
	t.Helper()
	_, actor, err := e.MintForRepos("report reader", role, 1, repositories)
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func TestReportVisibleLedgerSum(t *testing.T) {
	var e Engine
	e.db.RepoSpend = map[string]float64{}
	e.db.Spent = 900
	actor := AccessEntry{Scope: "selected"}
	fee := .1000005
	for i := range 201 {
		name := fmt.Sprintf("org/repo-%03d", i)
		e.cfg.Repos = append(e.cfg.Repos, Repo{Name: name})
		if i < 200 {
			actor.Repositories = append(actor.Repositories, name)
			e.db.RepoSpend[name] = fee
		} else {
			e.db.RepoSpend[name] = 100
		}
	}
	if r := e.reportLocked(actor); r.Spent != fee*200 || len(r.RepoLimits) != 200 || r.Planning != nil {
		t.Fatalf("scoped ledger %.17g for %d repos", r.Spent, len(r.RepoLimits))
	}
	if r := e.reportLocked(AccessEntry{Scope: "all"}); r.Spent != e.db.Spent {
		t.Fatal("global ledger must retain the authoritative balance")
	}
}

func TestReportCurrentGrant(t *testing.T) {
	e := offline(t)
	activateFixture(t, e)
	_, session := loginFixture(t, e, testPhrase)
	_, second := loginFixture(t, e, testPhrase)
	reader := reportDelegate(t, e, "viewer", "demo/checkout")
	check := func(actor AccessEntry, valid bool) {
		t.Helper()
		for _, read := range []func(AccessEntry, string) (TaskView, error){
			e.TokenHistoryView,
			func(a AccessEntry, prior string) (TaskView, error) { return e.StateView(a, "report", prior) },
		} {
			if valid {
				out, err := read(actor, "")
				if err != nil || out.ETag == "" || out.Body == nil {
					t.Fatal("missing authorized report", err)
				}
				same, err := read(actor, out.ETag)
				if err != nil || same.ETag != out.ETag || same.Body != nil {
					t.Fatal("missing conditional response", err)
				}
				continue
			}
			current, err := read(second, "")
			if err != nil || current.ETag == "" {
				t.Fatal("independent session lost access", err)
			}
			for _, prior := range []string{"", current.ETag} {
				out, err := read(actor, prior)
				if !errors.Is(err, ErrAccountCredentials) || out.ETag != "" || out.StateTag != "" || out.Body != nil {
					t.Fatal("report must recheck access before resolving a validator", err)
				}
			}
		}
	}
	check(session, true)
	check(reader, true)
	if err := e.LogoutAccount(session, false); err != nil {
		t.Fatal(err)
	}
	if err := e.RevokeToken(reader.ID); err != nil {
		t.Fatal(err)
	}
	check(session, false)
	check(reader, false)
	check(second, true)
}

func TestTokenReportPlanningRetention(t *testing.T) {
	root := AdminEntry()
	deployment := offline(t)
	viewer := reportDelegate(t, deployment, "viewer")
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
			e := &Engine{db: State{Mode: tc.mode, Plans: plans, Access: deployment.db.Access}}
			view, err := e.StateView(tc.actor, "report", "")
			if tc.actor.ID == scoped.ID {
				// Even the underlying projection must exclude planning from
				// a scoped admin. Such an identity cannot be authenticated.
				if !errors.Is(err, ErrAccountCredentials) || view.Body != nil || view.ETag != "" {
					t.Fatal("unexpected scoped admin grant", err)
				}
				view.Body, err = json.Marshal(e.reportLocked(scoped))
			}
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
