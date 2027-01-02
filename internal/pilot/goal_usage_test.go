package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func readGoalUsage(t *testing.T, e *Engine, actor AccessEntry, id, prior string) (TaskView, goalUsageView) {
	t.Helper()
	view, err := e.GoalUsageView(actor, id, prior)
	var data goalUsageView
	if err != nil || view.ETag == "" || view.ETag == prior || view.StateTag == "" || json.Unmarshal(view.Body, &data) != nil {
		t.Fatal("missing fresh goal usage", err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(view.Body, &fields) != nil || len(fields) != 9 || data.View != "goal_usage" || data.GoalID != id ||
		data.Mode != e.db.Mode || data.Day != e.db.Day || data.Repo != e.goalSteps[id][0].Repo ||
		data.StepCount != len(e.goalSteps[id]) || len(data.Tasks) != data.StepCount || data.Labels == nil {
		t.Fatal("unexpected goal usage projection", string(view.Body))
	}
	for i, task := range data.Tasks {
		s := e.goalSteps[id][i]
		if task.ID != s.ID || task.Repo != data.Repo || task.Status != s.Status || task.Cost != s.Cost ||
			!task.Created.Equal(s.Created) || task.Calls == nil || len(task.Calls) != len(s.Calls) {
			t.Fatalf("step %d missing or out of order", i)
		}
	}
	same, err := e.GoalUsageView(actor, id, view.ETag)
	if err != nil || same.Body != nil || same.ETag != view.ETag || same.StateTag != view.StateTag {
		t.Fatal("invalid conditional response", err)
	}
	return view, data
}

func TestGoalUsageArchivedCalls(t *testing.T) {
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	g, _, err := e.CreateGoal(goalPlan())
	if err != nil {
		t.Fatal(err)
	}
	// The third step runs first, gets rejected, and is archived before retry.
	f.reject = true
	task := e.goalSteps[g][2]
	if !e.step(t.Context()) || len(task.Calls) != 2 || task.Cost <= 0 || e.Action(task.ID, "cancel") != nil ||
		e.Action(task.ID, "archive") != nil || len(f.publications) != 0 {
		t.Fatal("missing paid archived step")
	}
	before, data := readGoalUsage(t, e, AdminEntry(), g, "")
	calls := data.Tasks[2].Calls
	if calls[0].Input != 100 || calls[1].Output != 50 || !calls[1].ReviewRejected || data.Cost != task.Cost {
		t.Fatal("lost actual coding or review usage", calls)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	restored, recovered := readGoalUsage(t, x, AdminEntry(), g, before.ETag)
	data.Day = recovered.Day // The restart may cross UTC midnight.
	if !reflect.DeepEqual(recovered, data) || !x.goalSteps[g][2].Archived {
		t.Fatal("restart changed archived goal usage")
	}

	// Other paid calls in this repository must not contribute even a label.
	sibling, _, err := x.CreateGoal(GoalRequest{Repo: task.Repo, Title: "Another goal", Steps: []GoalStep{{Title: "Other"}}})
	if err != nil {
		t.Fatal(err)
	}
	reader := reportDelegate(t, x, "viewer", task.Repo)
	x.goalSteps[sibling][0].Calls = []CallRecord{{Model: "other-model", Cost: 3, Status: "ok"}}
	x.db.Plans = []planReceipt{{PlanRecord: PlanRecord{Repo: task.Repo, Call: CallRecord{Stage: "goal", Model: "planner-only", Status: "ok", Cost: 2}}}}
	x.SetProviderKeys(map[string]string{"primary": "fixture-private-model"})
	archived := x.goalSteps[g][2]
	archived.Calls[0].Model = "fixture-private-model"
	x.goalSteps[g][1].Cost = .01 // Another step has a legacy charge without a retained receipt.
	x.invalidateView()
	want := x.GoalBoard().Goals[1].Cost
	original := digest(x.db)
	for _, actor := range []AccessEntry{AdminEntry(), reader} {
		full, err := x.StateView(actor, "usage", "")
		if err != nil {
			t.Fatal(err)
		}
		view, scoped := readGoalUsage(t, x, actor, g, full.ETag)
		if view.StateTag != full.StateTag || scoped.Cost != want || len(scoped.Labels) != 2 ||
			scoped.Labels[scoped.Tasks[2].Calls[0].Label].Model != privateText {
			t.Fatal("wrong lifetime cost, model or generation")
		}
		requirePrivate(t, json.RawMessage(view.Body), "fixture-private-model", "planner-only", "other-model",
			"planning_calls", "spent_usd", "repo_limits", sibling, goalPlan().Title)
	}
	if digest(x.db) != original {
		t.Fatal("projection changed stored calls")
	}
	// Narrowing a single sibling's path policy hides all labels in that goal.
	x.goalSteps[g][1].Files = []string{"src/private/file"}
	x.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	x.invalidateView()
	hidden, scoped := readGoalUsage(t, x, reader, g, restored.ETag)
	if scoped.Cost != want || len(scoped.Labels) != 1 || scoped.Labels[0] != (usageLabel{Name: privateText, Model: privateText, Provider: privateText}) ||
		scoped.Tasks[2].Calls[0].Input != 100 || scoped.Tasks[2].Calls[1].ReviewRejected {
		t.Fatal("path policy hid accounting or disclosed private labels", string(hidden.Body))
	}
}

func TestGoalUsageCurrentGrant(t *testing.T) {
	e := offline(t)
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/other", Base: "main", Paths: []string{"src/"}})
	create := func(repo, title string) string {
		t.Helper()
		id, _, err := e.CreateGoal(GoalRequest{Repo: repo, Title: title, Steps: []GoalStep{{Title: "Build"}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	g := create("demo/checkout", "Checkout")
	sibling := create("demo/checkout", "Documentation")
	other := create("demo/other", "Other")
	activateFixture(t, e)
	_, session := loginFixture(t, e, testPhrase)
	_, second := loginFixture(t, e, testPhrase)
	reader := reportDelegate(t, e, "viewer", "demo/checkout")
	first, empty := readGoalUsage(t, e, session, g, "")
	if empty.Cost != 0 || len(empty.Labels) != 0 || !bytes.Contains(first.Body, []byte(`"agent_calls":[]`)) {
		t.Fatal("missing empty step")
	}
	readGoalUsage(t, e, session, sibling, first.ETag)
	readGoalUsage(t, e, second, g, first.ETag)
	prior, _ := readGoalUsage(t, e, reader, g, first.ETag)
	reject := func(actor AccessEntry, id, tag string, want error) {
		t.Helper()
		view, err := e.GoalUsageView(actor, id, tag)
		if !errors.Is(err, want) || view.Body != nil || view.ETag != "" || view.StateTag != "" {
			t.Fatal("unexpected response", err, view)
		}
	}
	for _, id := range []string{"", "abcdef", "ABCDEF1234567890", "1234567890abcdef ", "1234567890abcdeg"} {
		reject(reader, id, prior.ETag, ErrInvalidTaskQuery)
	}
	for _, id := range []string{"0000000000000000", other} {
		reject(reader, id, prior.ETag, ErrNoTask)
	}
	if !e.step(t.Context()) {
		t.Fatal("demo step did not run")
	}
	changed, result := readGoalUsage(t, e, reader, g, prior.ETag)
	if result.Cost != 0 || len(result.Tasks[0].Calls) == 0 || result.Tasks[0].Calls[0].Status != "simulated" {
		t.Fatal("incorrect demo receipts")
	}
	e.dayAt(now().Add(24 * time.Hour))
	next, _ := readGoalUsage(t, e, reader, g, changed.ETag)
	input := accountInput()
	input.Repositories = &[]string{"demo/other"}
	if _, err := e.UpdateAccount(session.ID, e.AccountList()[0].Revision, input); err != nil {
		t.Fatal(err)
	}
	reject(session, g, first.ETag, ErrAccountCredentials)
	_, narrowed := loginFixture(t, e, testPhrase)
	reject(narrowed, g, first.ETag, ErrNoTask)
	readGoalUsage(t, e, narrowed, other, first.ETag)
	if err := e.RevokeToken(reader.ID); err != nil {
		t.Fatal(err)
	}
	reject(reader, g, next.ETag, ErrAccountCredentials)
}
