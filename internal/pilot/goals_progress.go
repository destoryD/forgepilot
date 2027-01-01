package pilot

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
)

type GoalStepProgress struct {
	GoalStep
	ID             string `json:"id"`
	Status         string `json:"status"`
	Completed      bool   `json:"completed"`
	Waiting        bool   `json:"waiting"`
	WaitingOn      []int  `json:"waiting_on,omitempty"`
	Blocked        bool   `json:"blocked"`
	BlockedBy      []int  `json:"blocked_by,omitempty"`
	Archived       bool   `json:"archived"`
	Paused         bool   `json:"paused,omitempty"`
	StatusPriority bool   `json:"prioritized"`
}

type GoalProgress struct {
	ID          string             `json:"id"`
	Repo        string             `json:"repo"`
	Base        string             `json:"base"`
	Title       string             `json:"title"`
	Description string             `json:"description,omitempty"`
	Created     time.Time          `json:"created_at"`
	Steps       []GoalStepProgress `json:"steps"`
	Completed   int                `json:"completed"`
	Blocked     int                `json:"blocked"`
	Waiting     int                `json:"waiting"`
	Cost        float64            `json:"cost_usd"`
	Disabled    bool               `json:"disabled"`
}
type GoalBoard struct {
	Mode         string         `json:"mode"`
	Paused       bool           `json:"paused"`
	StorageFault bool           `json:"storage_fault"`
	Remaining    int            `json:"remaining"`
	MaxTasks     int            `json:"max_tasks"`
	Repositories []string       `json:"repositories"`
	Goals        []GoalProgress `json:"goals"`
}

// Derive progress from current tasks, including archived ones. A failed,
// cancelled or closed ancestor blocks its whole downstream subgraph. Retrying
// it automatically clears the blockage without editing any stored edges.
func (e *Engine) GoalBoard() GoalBoard {
	return e.GoalsFor(AdminEntry())
}

func (e *Engine) GoalsFor(actor AccessEntry) GoalBoard {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	return e.goalsLocked(actor)
}

// GoalView checks the current grant and UTC quota before accepting a
// validator. A matching poll must not traverse goals or their dependencies.
func (e *Engine) GoalView(actor AccessEntry, prior string) (TaskView, error) {
	e.mu.Lock()
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		e.mu.Unlock()
		return TaskView{}, ErrAccountCredentials
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	// Global readers share a state signal, but not a browser validator.
	binding := digest([]any{tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories})
	out := TaskView{StateTag: tag, ETag: `"goals.` + binding + `"`}
	if out.ETag == prior {
		e.mu.Unlock()
		return out, nil
	}
	board := e.goalsLocked(actor)
	e.mu.Unlock()

	// All mutable slices are detached. Preserve the original JSON encoding.
	var buf bytes.Buffer
	err := json.NewEncoder(&buf).Encode(board)
	out.Body = buf.Bytes()
	return out, err
}

func (e *Engine) goalsLocked(actor AccessEntry) GoalBoard {
	b := GoalBoard{Mode: e.db.Mode, Paused: e.db.Paused, StorageFault: e.fault != nil, Remaining: max(0, e.cfg.Daily-e.db.Today), MaxTasks: maxGoalSteps, Repositories: []string{}, Goals: make([]GoalProgress, 0, len(e.db.Goals))}
	for _, r := range e.cfg.Repos {
		if !e.disabled(r.Name) && actor.AllowsRepo(r.Name) {
			b.Repositories = append(b.Repositories, r.Name)
		}
	}
	for _, g := range e.db.Goals {
		if !actor.AllowsRepo(g.Repo) {
			continue
		}
		r, ok := e.cfg.repo(g.Repo)
		hidden := e.hiddenGoal(g.ID, nil)
		p := GoalProgress{ID: g.ID, Repo: g.Repo, Base: g.Base, Created: g.Created, Disabled: hidden || !ok || r.Base != g.Base || e.disabled(g.Repo),
			Steps: make([]GoalStepProgress, 0, len(g.Steps))}
		if hidden {
			p.Title, p.Base = "旧目标 · 路径范围已变更", ""
		} else {
			p.Title, p.Description = publicText(g.Title), publicText(g.Description)
		}
		for i, s := range g.Steps {
			t := e.goalTasks[g.taskID(i)]
			if hidden {
				s.Title, s.Description, s.Milestone = hiddenTaskTitle, "", ""
			} else {
				s.Title, s.Description, s.Milestone = publicText(s.Title), publicText(s.Description), publicText(s.Milestone)
			}
			s.DependsOn = slices.Clone(s.DependsOn)
			item := GoalStepProgress{GoalStep: s, ID: t.ID, Status: t.Status, Archived: t.Archived, Paused: t.Paused, StatusPriority: t.Prioritized}
			item.Completed = e.goalDone(t)
			if item.Completed {
				p.Completed++
			}
			item.Waiting = t.Status == "queued" && !e.dependenciesMet(t)
			item.Blocked = t.Status == "failed" || t.Status == "closed" || t.Status == "cancelled"
			p.Cost += t.Cost
			p.Steps = append(p.Steps, item)
		}
		p.resolveDependencies()
		b.Goals = append(b.Goals, p)
	}
	return b
}

// Plans are validated DAGs with one-based, sorted edges. WaitingOn keeps
// unfinished direct dependencies even when a queued step is blocked. Only
// failed, closed and cancelled steps contribute their own number to BlockedBy.
func (p *GoalProgress) resolveDependencies() {
	var visited [maxGoalSteps]bool
	var blockers func(int) []int
	blockers = func(i int) []int {
		step := &p.Steps[i]
		if visited[i] || !step.Waiting && !step.Blocked {
			return step.BlockedBy
		}
		visited[i] = true
		var causes [maxGoalSteps]bool
		causes[i] = step.Blocked
		for _, dep := range step.DependsOn {
			if p.Steps[dep-1].Completed {
				continue
			}
			if step.Waiting {
				step.WaitingOn = append(step.WaitingOn, dep)
			}
			for _, root := range blockers(dep - 1) {
				causes[root-1] = true
			}
		}
		for j, blocked := range causes[:len(p.Steps)] {
			if blocked {
				step.BlockedBy = append(step.BlockedBy, j+1)
			}
		}
		if len(step.BlockedBy) > 0 {
			step.Blocked, step.Waiting = true, false
		}
		return step.BlockedBy
	}
	for i := range p.Steps {
		if len(blockers(i)) > 0 {
			p.Blocked++
		} else if p.Steps[i].Waiting {
			p.Waiting++
		}
	}
}
