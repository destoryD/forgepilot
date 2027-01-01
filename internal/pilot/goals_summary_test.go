package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Compare the complete JSON shape against a whitelist derived from the
// full board, including top-level flags, row order and redacted strings.
func checkGoalProjection(t *testing.T, body []byte, full GoalBoard, selected string) {
	t.Helper()
	encoded, err := json.Marshal(full)
	var want, got map[string]any
	if err != nil || json.Unmarshal(encoded, &want) != nil || json.Unmarshal(body, &got) != nil {
		t.Fatal("invalid goal projection")
	}
	for _, entry := range want["goals"].([]any) {
		row := entry.(map[string]any)
		if row["id"] == selected {
			continue
		}
		for key := range row {
			switch key {
			case "id", "repo", "title", "completed", "blocked", "steps":
			default:
				delete(row, key)
			}
		}
		row["summary"] = true
		for _, value := range row["steps"].([]any) {
			step := value.(map[string]any)
			for key := range step {
				if key != "title" && key != "milestone" {
					delete(step, key)
				}
			}
		}
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatal("unexpected fields, order, visibility or counts in goal projection")
	}
}

func TestGoalSummaryProjection(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"daily_tasks":150}`)
	root := AdminEntry()
	for i := range 20 {
		plan := goalPlan()
		plan.Title = fmt.Sprintf("目标 %d", i)
		if i == 1 {
			plan.Title = "password: hidden-goal"
			plan.Steps[0].Title = "token=hidden-step"
			plan.Steps[2].Milestone = "secret: hidden-stage"
		}
		if _, created, err := e.CreateGoal(plan); err != nil || !created {
			t.Fatal("create goal", err)
		}
	}
	full, err := e.GoalView(root, "")
	if err != nil {
		t.Fatal(err)
	}
	first := e.db.Goals[0].ID
	short, err := e.GoalSummaryView(root, first, full.ETag)
	if err != nil || short.ETag == full.ETag || !bytes.Equal(short.Body, full.Body) {
		t.Fatal("the first twenty visible plans must remain complete")
	}
	newID, created, err := e.CreateGoal(goalPlan())
	if err != nil || !created {
		t.Fatal(err)
	}
	cancelled := e.goalSteps[newID][1].ID
	if e.Action(cancelled, "cancel") != nil || e.Action(cancelled, "archive") != nil || !e.step(t.Context()) {
		t.Fatal("missing archived blocker or completed sibling")
	}
	fullBoard := e.GoalBoard()
	if g := fullBoard.Goals[0]; g.ID != newID || g.Blocked != 3 || g.Completed != 1 || !g.Steps[1].Archived {
		t.Fatal("priority and plan order diverged")
	}
	expanded, err := e.GoalSummaryView(root, first, short.ETag)
	if err != nil || expanded.ETag == short.ETag {
		t.Fatal("stale threshold", err)
	}
	checkGoalProjection(t, expanded.Body, fullBoard, first)
	requirePrivate(t, string(expanded.Body), "hidden-goal", "hidden-step", "hidden-stage", cancelled)
	fallback, err := e.GoalSummaryView(root, "", expanded.ETag)
	if err != nil {
		t.Fatal(err)
	}
	checkGoalProjection(t, fallback.Body, fullBoard, newID)
	absent, err := e.GoalSummaryView(root, "0000000000000000", fallback.ETag)
	if err != nil || !bytes.Equal(absent.Body, fallback.Body) || absent.ETag == fallback.ETag {
		t.Fatal("missing focus changed the fallback or reused its validator")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := accessDemo(t, e.defaults)
	defer x.Close()
	restored, err := x.GoalSummaryView(root, first, expanded.ETag)
	if err != nil || !bytes.Equal(restored.Body, expanded.Body) {
		t.Fatal("restart changed projection", err)
	}
	if x.Action(cancelled, "restore") != nil || x.Action(cancelled, "retry") != nil {
		t.Fatal("blocked parent could not be retried")
	}
	changed, err := x.GoalSummaryView(root, first, restored.ETag)
	if err != nil || x.GoalBoard().Goals[0].Blocked != 0 {
		t.Fatal("stale progress", err)
	}
	checkGoalProjection(t, changed.Body, x.GoalBoard(), first)

	// A changed scope hides the whole plan, even for the abbreviated row.
	x.goalSteps[newID][1].Files = []string{"src/private/internal.go"}
	x.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	x.invalidateView()
	for _, focus := range []string{first, newID} {
		view, err := x.GoalSummaryView(root, focus, changed.ETag)
		if err != nil {
			t.Fatal(err)
		}
		checkGoalProjection(t, view.Body, x.GoalBoard(), focus)
		requirePrivate(t, string(view.Body), goalPlan().Title, "src/private/internal.go")
	}
}

func TestGoalSummaryValidators(t *testing.T) {
	e := offline(t)
	if _, _, err := e.CreateGoal(goalPlan()); err != nil {
		t.Fatal(err)
	}
	activateFixture(t, e)
	_, first := loginFixture(t, e, testPhrase)
	_, second := loginFixture(t, e, testPhrase)
	focus := e.db.Goals[0].ID
	a, err := e.GoalSummaryView(first, focus, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.GoalSummaryView(second, focus, a.ETag)
	if err != nil || !bytes.Equal(a.Body, b.Body) || a.ETag == b.ETag {
		t.Fatal("summary shared across sessions")
	}
	// A 304 must not inspect even the selected goal's tasks.
	index := e.goalSteps
	e.goalSteps = nil
	cached, err := e.GoalSummaryView(second, focus, b.ETag)
	e.goalSteps = index
	if err != nil || cached.Body != nil || cached.ETag != b.ETag || cached.StateTag != b.StateTag {
		t.Fatal("uncached summary")
	}
	e.db.Day = now().AddDate(0, 0, -1).Format(time.DateOnly)
	fresh, err := e.GoalSummaryView(second, focus, b.ETag)
	if err != nil || bytes.Equal(fresh.Body, b.Body) || fresh.ETag == b.ETag {
		t.Fatal("summary quota did not roll over")
	}
	input := accountInput()
	input.Role = "viewer"
	if _, err := e.UpdateAccount(second.ID, e.AccountList()[0].Revision, input); err != nil {
		t.Fatal(err)
	}
	if stale, err := e.GoalSummaryView(second, focus, fresh.ETag); !errors.Is(err, ErrAccountCredentials) || stale.ETag != "" || stale.Body != nil {
		t.Fatal("summary accepted stale session")
	}
}
