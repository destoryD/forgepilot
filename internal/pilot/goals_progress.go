package pilot

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type GoalStepProgress struct {
	GoalStep
	QueueActions     []string `json:"queue_actions,omitempty"`
	QueuePublication bool     `json:"queue_publication,omitempty"`
	ID               string   `json:"id"`
	Status           string   `json:"status"`
	Completed        bool     `json:"completed"`
	Waiting          bool     `json:"waiting"`
	WaitingOn        []int    `json:"waiting_on,omitempty"`
	Blocked          bool     `json:"blocked"`
	BlockedBy        []int    `json:"blocked_by,omitempty"`
	Archived         bool     `json:"archived"`
	Paused           bool     `json:"paused,omitempty"`
	StatusPriority   bool     `json:"prioritized"`
}

type GoalProgress struct {
	QueueRevision string             `json:"queue_revision,omitempty"`
	ID            string             `json:"id"`
	Repo          string             `json:"repo"`
	Base          string             `json:"base"`
	Title         string             `json:"title"`
	Description   string             `json:"description,omitempty"`
	Created       time.Time          `json:"created_at"`
	Steps         []GoalStepProgress `json:"steps"`
	Completed     int                `json:"completed"`
	Blocked       int                `json:"blocked"`
	Waiting       int                `json:"waiting"`
	Cost          float64            `json:"cost_usd"`
	Disabled      bool               `json:"disabled"`
}
type GoalBoard struct {
	Mode            string            `json:"mode"`
	Paused          bool              `json:"paused"`
	StorageFault    bool              `json:"storage_fault"`
	Remaining       int               `json:"remaining"`
	MaxTasks        int               `json:"max_tasks"`
	Repositories    []string          `json:"repositories"`
	RepositoryBases map[string]string `json:"repository_bases"`
	Goals           []GoalProgress    `json:"goals"`
}

// Derive progress from current tasks, including archived ones. A failed,
// cancelled or closed ancestor blocks its whole downstream subgraph. Retrying
// it automatically clears the blockage without editing any stored edges.
func (e *Engine) GoalBoard() GoalBoard {
	return e.GoalsFor(AdminEntry())
}

func (e *Engine) GoalsFor(actor AccessEntry) GoalBoard {
	e.mu.Lock()
	e.day()
	board := e.goalsLocked(actor)
	e.mu.Unlock()
	board.redactText(e)
	return board
}

// GoalView preserves the original full response for existing clients.
func (e *Engine) GoalView(actor AccessEntry, prior string) (TaskView, error) {
	return e.goalView(actor, false, "", prior)
}

func (e *Engine) GoalSummaryView(actor AccessEntry, focus, prior string) (TaskView, error) {
	if focus != "" && (len(focus) != 16 || strings.Trim(focus, "0123456789abcdef") != "") {
		return TaskView{}, ErrInvalidTaskQuery
	}
	return e.goalView(actor, true, focus, prior)
}

// Check the current grant and UTC quota before accepting a validator.
// Do not resolve even an absent or inaccessible focus on a matching poll.
func (e *Engine) goalView(actor AccessEntry, summary bool, focus, prior string) (TaskView, error) {
	e.mu.Lock()
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		e.mu.Unlock()
		return TaskView{}, ErrAccountCredentials
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	binding := digest([]any{"goals-v3", tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, e.db.Day, summary, focus})
	out := TaskView{StateTag: tag, ETag: `"goals.` + binding + `"`}
	if out.ETag == prior {
		e.mu.Unlock()
		return out, nil
	}
	var board interface{ redactText(*Engine) }
	if summary {
		if short := e.goalSummaryLocked(actor, focus); short != nil {
			board = short
		}
	}
	if board == nil {
		board = e.goalsLocked(actor)
	}
	e.mu.Unlock()

	// The board owns its base map and slices after releasing the lock.
	board.redactText(e)
	var buf bytes.Buffer
	err := json.NewEncoder(&buf).Encode(board)
	out.Body = buf.Bytes()
	return out, err
}

func (e *Engine) goalHeaderLocked(actor AccessEntry) GoalBoard {
	b := GoalBoard{Mode: e.db.Mode, Paused: e.db.Paused, StorageFault: e.fault != nil, Remaining: max(0, e.cfg.Daily-e.db.Today), MaxTasks: maxGoalSteps, Repositories: []string{}}
	b.RepositoryBases = make(map[string]string)
	for _, r := range e.cfg.Repos {
		if !e.disabled(r.Name) && actor.AllowsRepo(r.Name) {
			b.Repositories = append(b.Repositories, r.Name)
			b.RepositoryBases[r.Name] = r.Base
		}
	}
	return b
}

func (e *Engine) goalsLocked(actor AccessEntry) GoalBoard {
	b := e.goalHeaderLocked(actor)
	scope := e.goalQueueScopeLocked(actor)
	b.Goals = make([]GoalProgress, 0, len(e.db.Goals))
	for _, g := range e.db.Goals {
		if actor.AllowsRepo(g.Repo) {
			b.Goals = append(b.Goals, e.goalProgressLocked(g, scope))
		}
	}
	return b
}

const hiddenGoalTitle = "旧目标 · 路径范围已变更"

// Both board layouts own their steps. Filter the detached strings outside
// the scheduler lock, sharing one bounded cache for this response only.
func (b GoalBoard) redactText(e *Engine) {
	cache := publicTextCache{}
	for i := range b.Goals {
		b.Goals[i].redactText(e, cache)
	}
}

func (cache publicTextCache) goalText(e *Engine, s string) string {
	if safe, ok := cache[s]; ok {
		return safe
	}
	return cache.text(e.redactCredential(s))
}

func (p *GoalProgress) redactText(e *Engine, cache publicTextCache) {
	p.Title, p.Description = cache.goalText(e, p.Title), cache.goalText(e, p.Description)
	for i := range p.Steps {
		s := &p.Steps[i]
		s.Title, s.Description = cache.goalText(e, s.Title), cache.goalText(e, s.Description)
		s.Milestone = cache.goalText(e, s.Milestone)
	}
}

func (e *Engine) goalProgressLocked(g Goal, scope string) GoalProgress {
	r, ok := e.cfg.repo(g.Repo)
	tasks := e.goalSteps[g.ID]
	hidden := slices.ContainsFunc(tasks, e.outsideTaskScope)
	p := GoalProgress{ID: g.ID, Repo: g.Repo, Base: g.Base, Created: g.Created, Disabled: hidden || !ok || r.Base != g.Base || e.disabled(g.Repo),
		Steps: make([]GoalStepProgress, 0, len(g.Steps))}
	if hidden {
		p.Title, p.Base = hiddenGoalTitle, ""
	} else {
		p.Title, p.Description = g.Title, g.Description
	}
	var settled costSum
	for i, s := range g.Steps {
		t := tasks[i]
		if hidden {
			s.Title, s.Description, s.Milestone = hiddenTaskTitle, "", ""
		}
		s.DependsOn = slices.Clone(s.DependsOn)
		p.Steps = append(p.Steps, GoalStepProgress{GoalStep: s, ID: t.ID, Status: t.Status, Archived: t.Archived, Paused: t.Paused, StatusPriority: t.Prioritized})
		settled.add(t.Cost)
	}
	p.Cost = settled.value()
	p.Completed, p.Blocked, p.Waiting = e.goalCounts(g, tasks, p.Steps)
	if !p.Disabled && scope != "" && len(tasks) > 0 {
		p.QueueRevision = e.goalQueueLocked(tasks, scope, p.Steps)
	}
	return p
}

// Both projections count the same validated DAG. One bit per step (at most
// 24) deduplicates shared blockers. Only expanded goals allocate edge lists.
func (e *Engine) goalCounts(g Goal, tasks []*Task, details []GoalStepProgress) (completed, blocked, waiting int) {
	var visited [maxGoalSteps]bool
	var roots [maxGoalSteps]uint32
	var visit func(int) uint32
	visit = func(i int) uint32 {
		if visited[i] {
			return roots[i]
		}
		visited[i] = true
		t := tasks[i]
		if e.goalDone(t) {
			completed++
			if details != nil {
				details[i].Completed = true
			}
			return 0
		}
		switch t.Status {
		case "failed", "closed", "cancelled":
			roots[i] = 1 << i
		case "queued":
		default:
			return 0
		}
		pending := false
		for _, dep := range g.Steps[i].DependsOn {
			if e.goalDone(tasks[dep-1]) {
				continue
			}
			pending = true
			if details != nil && t.Status == "queued" {
				details[i].WaitingOn = append(details[i].WaitingOn, dep)
			}
			roots[i] |= visit(dep - 1)
		}
		if roots[i] != 0 {
			blocked++
			if details != nil {
				details[i].Blocked = true
				for j := range tasks {
					if roots[i]&(1<<j) != 0 {
						details[i].BlockedBy = append(details[i].BlockedBy, j+1)
					}
				}
			}
		} else if pending {
			waiting++
			if details != nil {
				details[i].Waiting = true
			}
		}
		return roots[i]
	}
	for i := range tasks {
		visit(i)
	}
	return
}
