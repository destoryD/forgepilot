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
	before := fullBoard.Goals[1].QueueRevision
	after := x.GoalBoard().Goals[1].QueueRevision
	if !accessDigest.MatchString(before) || !accessDigest.MatchString(after) || before == after ||
		bytes.Count(restored.Body, []byte(after)) != 1 || bytes.Count(expanded.Body, []byte(before)) != 1 {
		t.Fatal("only the expanded goal should have a new queue revision")
	}
	same := bytes.Replace(restored.Body, []byte(after), []byte(before), 1)
	if err != nil || !bytes.Equal(same, expanded.Body) {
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

func TestGoalBoardConfiguredText(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"daily_tasks":150}`)
	e.dayAt(now().UTC().AddDate(0, 0, 1))
	const marker = "fixture-label-731"
	plan := GoalRequest{Repo: "demo/checkout", Title: "Deploy " + marker, Description: marker,
		Steps: []GoalStep{
			{Title: marker, Description: "Details for " + marker, Milestone: "Phase " + marker},
			{Title: "Publish", Description: "Keep spacing  here", Milestone: "Release"},
		}}
	id, created, err := e.CreateGoal(plan)
	if err != nil || !created {
		t.Fatal("create goal", err)
	}
	for i := range fullGoalLimit {
		other := GoalRequest{Repo: plan.Repo, Title: fmt.Sprintf("Other %d", i), Steps: []GoalStep{{Title: "Publish"}}}
		if _, created, err := e.CreateGoal(other); err != nil || !created {
			t.Fatal("create sibling", err)
		}
	}
	// A stored plan can predate a newly configured provider. These labels
	// deliberately do not match the generic sensitive-text pattern.
	if e.GoalBoard().Goals[fullGoalLimit].Title != plan.Title {
		t.Fatal("ordinary fixture label already hidden")
	}
	reader := reportDelegate(t, e, "viewer", plan.Repo)
	e.SetProviderKeys(map[string]string{"example": marker})
	before := digest(e.db)
	for _, actor := range []AccessEntry{AdminEntry(), reader} {
		board := e.GoalsFor(actor)
		g := board.Goals[fullGoalLimit]
		if g.ID != id || g.Title != privateText || g.Description != privateText || g.Steps[0].Title != privateText ||
			g.Steps[0].Description != privateText || g.Steps[0].Milestone != privateText ||
			!reflect.DeepEqual(g.Steps[1].GoalStep, plan.Steps[1]) {
			t.Fatal("goal text was not selectively redacted")
		}
		tag := actor.ViewTag(e.revisionPulse.tag)
		for _, focus := range []string{"", id, board.Goals[0].ID} {
			summary := focus != ""
			old := `"goals.` + digest([]any{"goals-v2", tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, e.db.Day, summary, focus}) + `"`
			view, err := e.goalView(actor, summary, focus, old)
			if err != nil || view.ETag == old || bytes.Contains(view.Body, []byte(marker)) {
				t.Fatal("stale or unfiltered goal response", err)
			}
			if summary {
				checkGoalProjection(t, view.Body, board, focus)
			} else if want, err := json.Marshal(board); err != nil || !bytes.Equal(bytes.TrimSpace(view.Body), want) {
				t.Fatal("full goal response diverged from board")
			}
		}
	}
	if digest(e.db) != before {
		t.Fatal("redaction rewrote stored plans")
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
	var x, y GoalBoard
	if err != nil || a.ETag == b.ETag || json.Unmarshal(a.Body, &x) != nil || json.Unmarshal(b.Body, &y) != nil || len(x.Goals) != 1 || len(y.Goals) != 1 {
		t.Fatal("summary shared across sessions")
	}
	from, to := x.Goals[0].QueueRevision, y.Goals[0].QueueRevision
	if !accessDigest.MatchString(from) || !accessDigest.MatchString(to) || from == to ||
		!bytes.Equal(bytes.Replace(a.Body, []byte(from), []byte(to), 1), b.Body) {
		t.Fatal("sessions must have identical data but independent queue confirmations")
	}
	if _, err := e.UpdateGoalQueue(second, GoalQueueRequest{GoalID: focus, Revision: from, Action: "pause", IDs: []string{x.Goals[0].Steps[0].ID}}); !errors.Is(err, ErrGoalQueueStale) {
		t.Fatal("accepted a different session's confirmation", err)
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
