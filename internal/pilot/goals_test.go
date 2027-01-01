package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"forgepilot/internal/forge"
)

func goalPlan() GoalRequest {
	return GoalRequest{Repo: "demo/checkout", Title: "联调结算", Description: "验证不可重复扣款", Steps: []GoalStep{
		{Title: "联调", Priority: true, DependsOn: []int{3, 2}},
		{Title: "检查库存", Milestone: "首轮", Description: "不允许负库存"},
		{Title: "检查订单", Milestone: "首轮", Priority: true},
		{Title: "完善说明", DependsOn: []int{1}},
	}}
}

func TestGoalDispatchRecovery(t *testing.T) {
	e := offline(t)
	input := goalPlan()
	id, created, err := e.CreateGoal(input)
	if err != nil || !created || id == "" {
		t.Fatal(err)
	}
	if input.Steps[0].DependsOn[0] != 3 {
		t.Fatal("mutated caller plan")
	}
	input.Steps[0].DependsOn[0] = 1
	board := e.GoalBoard()
	g := board.Goals[0]
	if board.Remaining != e.cfg.Daily-4 || g.Waiting != 2 || g.Blocked != 0 || g.Completed != 0 || g.Steps[0].DependsOn[0] != 2 {
		t.Fatal(board)
	}
	g.Steps[0].DependsOn[0] = 1
	if err := e.validateState(); err != nil {
		t.Fatal("external mutation reached stored plan", err)
	}
	if !e.step(t.Context()) || e.find(g.Steps[2].ID).Status != "pr_open" {
		t.Fatal("urgent root not first")
	}
	root := g.Steps[1].ID
	if err := e.Action(root, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := e.Action(g.Steps[0].ID, "prioritize"); err != nil {
		t.Fatal(err)
	}
	g = e.GoalBoard().Goals[0]
	if g.Blocked != 3 || g.Waiting != 0 || g.Completed != 1 || !g.Steps[3].Blocked || e.step(t.Context()) {
		t.Fatal("dispatched blocked dependency", g)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.delay = 0
	if reopened.step(t.Context()) || reopened.GoalBoard().Goals[0].Blocked != 3 {
		t.Fatal("restart lost dependency status")
	}
	if err := reopened.Action(root, "retry"); err != nil {
		t.Fatal(err)
	}
	if reopened.GoalBoard().Goals[0].Waiting != 2 {
		t.Fatal("retry did not release blocked state")
	}
	for _, i := range []int{1, 0, 3} {
		if !reopened.step(t.Context()) || reopened.find(g.Steps[i].ID).Status != "pr_open" {
			t.Fatalf("task %d out of order", i+1)
		}
	}
	if reopened.step(t.Context()) || reopened.GoalBoard().Goals[0].Completed != 4 {
		t.Fatal("not completed")
	}
	if err := reopened.Action(root, "archive"); err != nil || reopened.GoalBoard().Goals[0].Completed != 4 {
		t.Fatal("archive lost progress", err)
	}
	if replay, created, err := reopened.CreateGoal(goalPlan()); err != nil || created || replay != id || len(reopened.db.Tasks) != 4 || reopened.db.Today != 4 {
		t.Fatal("duplicate plan", replay, created, err)
	}
}

func TestGoalLiveRequiresMergedPR(t *testing.T) {
	for _, outcome := range []string{"merged", "closed", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			e, f := liveHarness(t)
			if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			plan := goalPlan()
			plan.Steps = []GoalStep{plan.Steps[1], {Title: "验收", DependsOn: []int{1}, Priority: true}}
			e.cfg.Approval = true
			if _, _, err := e.CreateGoal(plan); err != nil {
				t.Fatal(err)
			}
			root := e.find(e.GoalBoard().Goals[0].Steps[0].ID)
			if !e.step(t.Context()) || root.Status != "awaiting_approval" || e.step(t.Context()) || len(f.requested) != 1 {
				t.Fatal(root)
			}
			for _, text := range []string{plan.Title, plan.Description, plan.Steps[0].Description, plan.Steps[0].Milestone} {
				if !strings.Contains(f.requested[0].Description, text) {
					t.Fatalf("missing context for worker: %q", text)
				}
			}
			if err := e.Decide(root.ID, root.ApprovalID, "approve", ""); err != nil {
				t.Fatal(err)
			}
			if !e.step(t.Context()) || root.Status != "pr_open" || e.step(t.Context()) {
				t.Fatal("unmerged PR unlocked task")
			}
			if outcome == "failed" {
				root.Max = root.Attempt
			}
			f.status = forge.Status{RepoID: 17, PRID: 123, State: outcome, HeadSHA: root.Head, Feedback: "check", BaseRef: root.Base, HeadRef: root.Branch}
			e.poll(t.Context())
			g := e.GoalBoard().Goals[0]
			if outcome == "merged" {
				if g.Completed != 1 || g.Blocked != 0 || !e.step(t.Context()) || len(f.requested) != 2 {
					t.Fatal("merge failed to unlock", g)
				}
			} else if g.Blocked != 2 || g.Completed != 0 || e.step(t.Context()) {
				t.Fatal("failed or closed dependency dispatched", g)
			}
		})
	}
}

func TestGoalValidationAndAtomicity(t *testing.T) {
	e := offline(t)
	for _, change := range []func(*GoalRequest){
		func(p *GoalRequest) { p.Repo = "other/repo" },
		func(p *GoalRequest) { p.Title = "  " },
		func(p *GoalRequest) { p.Steps = nil },
		func(p *GoalRequest) { p.Steps = make([]GoalStep, maxGoalSteps+1) },
		func(p *GoalRequest) { p.Steps[1].DependsOn = []int{4} },
		func(p *GoalRequest) { p.Steps[0].DependsOn = []int{0} },
		func(p *GoalRequest) { p.Steps[0].DependsOn = []int{5} },
		func(p *GoalRequest) { p.Steps[0].DependsOn = []int{1} },
		func(p *GoalRequest) { p.Steps[0].DependsOn = []int{2, 2} },
		func(p *GoalRequest) { p.Steps[0].Title = "multiline\ntitle" },
		func(p *GoalRequest) { p.Steps[0].Description = strings.Repeat("x", 701) },
		func(p *GoalRequest) { p.Steps[3].Title = p.Steps[0].Title },
	} {
		p := goalPlan()
		change(&p)
		if _, _, err := e.CreateGoal(p); err == nil {
			t.Fatalf("invalid plan accepted: %v", p)
		}
	}
	e.cfg.Disabled = []string{"demo/checkout"}
	if _, _, err := e.CreateGoal(goalPlan()); err == nil {
		t.Fatal("disabled repository")
	}
	e.cfg.Disabled = nil
	e.cfg.Daily = 3
	if _, _, err := e.CreateGoal(goalPlan()); err == nil {
		t.Fatal("exceeded quota")
	}
	e.cfg.Daily = 4
	e.path = filepath.Join(e.cfg.Data, "missing", "state.json")
	if _, _, err := e.CreateGoal(goalPlan()); err == nil || !e.db.Paused {
		t.Fatal("ignored write failure")
	}
	if len(e.db.Goals)+len(e.db.Tasks)+len(e.goalTasks)+len(e.goalSteps)+e.db.Today != 0 {
		t.Fatal("partial goal persisted")
	}
}

func TestGoalConcurrentReplay(t *testing.T) {
	e := offline(t)
	e.cfg.Daily = 4
	var wg sync.WaitGroup
	var creates atomic.Int32
	plan := goalPlan()
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, created, err := e.CreateGoal(plan)
			if err != nil || id == "" {
				t.Errorf("create failed %v", err)
			}
			if created {
				creates.Add(1)
			}
			if len(e.GoalBoard().Goals) != 1 {
				t.Error("inconsistent snapshot")
			}
		}()
	}
	wg.Wait()
	if creates.Load() != 1 || len(e.db.Tasks) != 4 || e.db.Today != 4 {
		t.Fatal("multiple plans created", creates.Load())
	}
	plan.Steps[0].Priority = false
	if _, _, err := e.CreateGoal(plan); err == nil || !strings.Contains(err.Error(), "同名") {
		t.Fatal("overwrote existing goal", err)
	}
}

func TestGoalRestoreRejectsDamage(t *testing.T) {
	for i, damage := range []func(*Engine, *Task){
		func(e *Engine, t *Task) { e.db.Goals = nil },
		func(e *Engine, t *Task) { t.DependsOn = nil },
		func(e *Engine, t *Task) { t.DependsOn[0] = t.ID },
		func(e *Engine, t *Task) { t.GoalID = "other" },
		func(e *Engine, t *Task) { t.GoalID = ""; t.Source = "manual" },
		func(e *Engine, t *Task) { t.Status = "running" },
		func(e *Engine, t *Task) { e.db.Goals[0].Steps[0].Title = "changed" },
		func(e *Engine, t *Task) { e.db.Goals = append(e.db.Goals, e.db.Goals[0]) },
		func(e *Engine, t *Task) { e.db.Tasks = e.db.Tasks[:3] },
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := offline(t)
			if _, _, err := e.CreateGoal(goalPlan()); err != nil {
				t.Fatal(err)
			}
			damage(e, e.find(e.db.Goals[0].taskID(0)))
			raw, err := json.Marshal(e.db)
			if err != nil || CheckState("demo", bytes.NewReader(raw)) == nil {
				t.Fatal("accepted inconsistent goal", err)
			}
		})
	}
}
