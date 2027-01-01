package pilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

// A mutation must invalidate the old view even when its body is unchanged.
func freshGoalView(t *testing.T, e *Engine, actor AccessEntry, prior string) (string, GoalBoard) {
	t.Helper()
	view, err := e.GoalView(actor, prior)
	var board GoalBoard
	if err != nil || view.ETag == prior || view.StateTag == "" || json.Unmarshal(view.Body, &board) != nil {
		t.Fatal("missing fresh view", err)
	}
	cached, err := e.GoalView(actor, view.ETag)
	if err != nil || cached.Body != nil || cached.ETag != view.ETag || cached.StateTag != view.StateTag {
		t.Fatal("unchanged view", err)
	}
	return view.ETag, board
}

func TestGoalViewQuotaAndSettings(t *testing.T) {
	e := offline(t)
	if _, _, err := e.CreateGoal(goalPlan()); err != nil {
		t.Fatal(err)
	}
	root := AdminEntry()
	tag, b := freshGoalView(t, e, root, "")
	if b.Remaining != e.cfg.Daily-4 {
		t.Fatal(b.Remaining)
	}
	e.db.Day = now().AddDate(0, 0, -1).Format(time.DateOnly)
	tag, b = freshGoalView(t, e, root, tag)
	if b.Remaining != e.cfg.Daily {
		t.Fatal("stale UTC day")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	tag, b = freshGoalView(t, e, root, tag)
	if !b.Paused {
		t.Fatal("pause not reflected")
	}
	applyPolicy(t, e, `{"daily_tasks":31,"disabled_repos":["demo/checkout"]}`)
	tag, b = freshGoalView(t, e, root, tag)
	if b.Remaining != 31 || len(b.Repositories) != 0 || !b.Goals[0].Disabled {
		t.Fatal("stale configuration")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := accessDemo(t, e.defaults)
	defer x.Close()
	_, b = freshGoalView(t, x, root, tag)
	if !b.Paused || b.Remaining != 31 {
		t.Fatal("restart changed quota or pause")
	}
}

func TestGoalViewRestoreConfirmation(t *testing.T) {
	e, _ := liveHarness(t)
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	tag, _ := freshGoalView(t, e, AdminEntry(), "")
	e.db.RestoreReview = restoreMarker()
	x, _ := bootCallSnapshot(t, e, encodeCallState(t, e.db))
	tag, _ = freshGoalView(t, x, AdminEntry(), tag)
	if err := x.ConfirmRestore(checkedReview(x.RestoreStatus().ID)); err != nil {
		t.Fatal(err)
	}
	_, b := freshGoalView(t, x, AdminEntry(), tag)
	if !b.Paused || x.RestoreStatus().Required {
		t.Fatal("confirmation must not resume work")
	}
}

func TestGoalViewSessionAndRepositoryChanges(t *testing.T) {
	e := offline(t)
	if _, _, err := e.CreateGoal(goalPlan()); err != nil {
		t.Fatal(err)
	}
	activateFixture(t, e)
	_, first := loginFixture(t, e, testPhrase)
	_, second := loginFixture(t, e, testPhrase)
	tag, _ := freshGoalView(t, e, first, "")
	tag, _ = freshGoalView(t, e, second, tag)
	input := accountInput()
	input.Role = "viewer"
	if _, err := e.UpdateAccount(second.ID, e.AccountList()[0].Revision, input); err != nil {
		t.Fatal(err)
	}
	if stale, err := e.GoalView(second, tag); !errors.Is(err, ErrAccountCredentials) || stale.ETag != "" || stale.Body != nil {
		t.Fatal("stale session accepted")
	}
	_, viewer := loginFixture(t, e, testPhrase)
	tag, _ = freshGoalView(t, e, viewer, tag)
	cfg := e.defaults
	cfg.Repos = []Repo{{Name: "demo/other", Base: "main", Paths: []string{"src/"}}}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := accessDemo(t, cfg)
	defer x.Close()
	_, changed := loginFixture(t, x, testPhrase)
	_, b := freshGoalView(t, x, changed, tag)
	if len(b.Repositories) != 0 || len(b.Goals) != 0 {
		t.Fatal("removed repository remained visible")
	}
}

func BenchmarkGoalView(b *testing.B) {
	benchmarkGoalBoards(b, false)
}

func BenchmarkGoalUniqueTitles(b *testing.B) {
	benchmarkGoalBoards(b, true)
}

func benchmarkGoalBoards(b *testing.B, unique bool) {
	for _, n := range []int{100, 1000} {
		cfg, _ := ReadConfig("")
		e := &Engine{cfg: cfg, db: State{Mode: "demo"}, goalTasks: map[string]*Task{}, goalSteps: map[string][]*Task{}}
		e.day()
		for i := range n {
			g := Goal{ID: fmt.Sprintf("%016x", i+1), Base: "main", Created: now(), GoalRequest: GoalRequest{Repo: "demo/checkout", Title: "Checkout"}}
			if unique {
				g.Title = fmt.Sprintf("Checkout %d", i+1)
			}
			for j := range 10 {
				s := GoalStep{Title: fmt.Sprintf("Update module %d", j), Description: "Add regression tests."}
				if unique {
					s.Title = fmt.Sprintf("Update module %d in project %d", j+1, i+1)
				}
				if j > 0 {
					s.DependsOn = []int{j}
				}
				g.Steps = append(g.Steps, s)
				id := g.taskID(j)
				e.goalTasks[id] = &Task{ID: id, Repo: g.Repo, Base: g.Base, Source: "goal", GoalID: g.ID, Title: s.Title, Status: "queued", DependsOn: g.dependencies(j)}
				e.goalSteps[g.ID] = append(e.goalSteps[g.ID], e.goalTasks[id])
			}
			e.db.Goals = append(e.db.Goals, g)
		}
		for _, summary := range []bool{false, true} {
			get := e.GoalView
			mode := "full"
			if summary {
				mode = "summary"
				get = func(actor AccessEntry, prior string) (TaskView, error) {
					return e.GoalSummaryView(actor, e.db.Goals[n-1].ID, prior)
				}
			}
			initial, err := get(AdminEntry(), "")
			if err != nil {
				b.Fatal(err)
			}
			for _, prior := range []string{"", initial.ETag} {
				name := mode
				if prior != "" {
					name += "-unchanged"
				}
				b.Run(fmt.Sprintf("%s-%d", name, n), func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						view, err := get(AdminEntry(), prior)
						if err != nil || (view.Body == nil) != (prior != "") {
							b.Fatal("invalid view", err)
						}
					}
					if prior == "" {
						b.ReportMetric(float64(len(initial.Body)), "body-B/op")
					}
				})
			}
		}
	}
}
