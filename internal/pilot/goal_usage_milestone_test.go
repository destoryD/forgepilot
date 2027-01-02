package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestGoalUsageMilestones(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Daily = 100
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/other", Base: "main", Paths: []string{"src/"}})
	e.dayAt(now().UTC().AddDate(0, 0, 1))
	const credential = "fixture-private-model-key"
	req := goalPlan()
	req.Steps[0].Milestone = " 发布 "
	req.Steps[3].Description = "里程碑 · 仅为说明"
	req.Steps = append(req.Steps,
		GoalStep{Title: "Sensitive", Milestone: "password=fixture-only"},
		GoalStep{Title: "Withheld", Milestone: privateText},
		GoalStep{Title: "Model key collision", Milestone: credential},
	)
	create := func(plan GoalRequest) string {
		t.Helper()
		id, created, err := e.CreateGoal(plan)
		if err != nil || !created {
			t.Fatal("fixture goal", err)
		}
		return id
	}
	id := create(req)
	create(GoalRequest{Repo: req.Repo, Title: "Sibling", Steps: []GoalStep{{Title: "Build", Milestone: "sibling-only"}}})
	other := create(GoalRequest{Repo: "demo/other", Title: "Other", Steps: []GoalStep{{Title: "Test", Milestone: "other-only"}}})
	reader := reportDelegate(t, e, "viewer", req.Repo)
	e.SetProviderKeys(map[string]string{"example": credential})
	tag := reader.ViewTag(e.revisionPulse.tag)
	old := `"goal_usage.` + digest([]any{"goal-usage-v2", tag, reader.ID, reader.sessionID, reader.Role, reader.Scope, reader.Repositories, e.db.Day, id}) + `"`

	check := func(actor AccessEntry, prior string, hidden bool) string {
		t.Helper()
		before := digest(e.db)
		view, _ := readGoalUsage(t, e, actor, id, prior)
		var rows struct {
			Tasks []map[string]any `json:"tasks"`
		}
		want := []string{"发布", "首轮", "首轮", "", "", "", ""}
		if json.Unmarshal(view.Body, &rows) != nil || len(rows.Tasks) != len(want) {
			t.Fatal("missing goal steps")
		}
		for i, task := range rows.Tasks {
			name, present := task["milestone"]
			if task["id"] != e.goalSteps[id][i].ID {
				t.Fatalf("wrong task order at step %d", i+1)
			}
			if hidden || want[i] == "" {
				if present || len(task) != 6 {
					t.Fatalf("expected no milestone at step %d: %+v", i+1, task)
				}
			} else if name != want[i] || len(task) != 7 {
				t.Fatalf("wrong milestone at step %d: %+v", i+1, task)
			}
		}
		requirePrivate(t, json.RawMessage(view.Body), req.Title, req.Description, "仅为说明", "password=fixture-only", credential,
			"sibling-only", "other-only", `"title"`, `"description"`, `"depends_on"`)
		if digest(e.db) != before {
			t.Fatal("reading milestones changed stored data")
		}
		return view.ETag
	}
	visible := check(reader, old, false)
	check(AdminEntry(), visible, false)
	if denied, err := e.GoalUsageView(reader, other, visible); !errors.Is(err, ErrNoTask) || denied.Body != nil || denied.ETag != "" {
		t.Fatal("cross-repository goal visible", err)
	}
	all, err := e.StateView(reader, "usage", "")
	if err != nil || bytes.Contains(all.Body, []byte(`"milestone"`)) {
		t.Fatal("ordinary usage received milestone names", err)
	}

	// The affected sibling has no milestone or calls. The same policy
	// still hides every name before any worker has started.
	e.goalSteps[id][3].Files = []string{"src/private/item"}
	e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	e.invalidateView()
	hidden := check(reader, visible, true)
	check(AdminEntry(), hidden, true)
	// A paid call on a different step must remain accounted for.
	e.appendCall(e.goalSteps[id][2], CallRecord{Time: now(), Stage: "code", Name: "writer", Cost: .125, Status: "ok"})
	e.invalidateView()
	check(reader, hidden, true)
	_, paid := readGoalUsage(t, e, reader, id, "")
	if paid.Cost != .125 || len(paid.Tasks[2].Calls) != 1 || len(paid.Labels) != 1 || paid.Labels[0].Name != privateText {
		t.Fatal("hidden goal lost charges or disclosed a label")
	}
}
