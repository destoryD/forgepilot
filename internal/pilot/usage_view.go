package pilot

import (
	"encoding/json"
	"slices"
	"time"
)

type usageView struct {
	View          string                  `json:"view"`
	Mode          string                  `json:"mode"`
	Day           string                  `json:"day"`
	Repos         []string                `json:"repositories"`
	RepoLimits    map[string]reportLedger `json:"repo_limits"`
	Spent         float64                 `json:"spent_usd"`
	Labels        []usageLabel            `json:"labels"`
	Tasks         []usageTask             `json:"tasks"`
	Planning      *[]usagePlan            `json:"planning_calls,omitempty"`
	PlanningAtCap bool                    `json:"planning_at_cap,omitempty"`
}

// Neither independent plans nor daily ledger entries carry a goal ID.
// Include only the authorized steps, their lifetime costs and retained calls.
type goalUsageView struct {
	View        string          `json:"view"`
	GoalID      string          `json:"goal_id"`
	Mode        string          `json:"mode"`
	Day         string          `json:"day"`
	Repo        string          `json:"repo"`
	StepCount   int             `json:"step_count"`
	Cost        float64         `json:"cost_usd"`
	SettledCost float64         `json:"settled_cost_usd,omitempty"`
	Labels      []usageLabel    `json:"labels"`
	Tasks       []goalUsageTask `json:"tasks"`
}

// Keep milestone names out of the cross-goal usage projection.
type goalUsageTask struct {
	usageTask
	Milestone string `json:"milestone,omitempty"`
}

func (e *Engine) GoalUsageView(actor AccessEntry, id, prior string) (TaskView, error) {
	if !goalQueueID(id) {
		return TaskView{}, ErrInvalidTaskQuery
	}
	e.mu.Lock()
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		e.mu.Unlock()
		return TaskView{}, ErrAccountCredentials
	}
	e.day()
	// Admission and restore validate one repository and immutable step order.
	// Unlike a board focus, a missing goal must never select a different one.
	steps := e.goalSteps[id]
	if len(steps) == 0 || !actor.AllowsRepo(steps[0].Repo) {
		e.mu.Unlock()
		return TaskView{}, ErrNoTask
	}
	tag := actor.ViewTag(e.revisionPulse.tag)
	binding := digest([]any{"goal-usage-v3", tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, e.db.Day, id})
	out := TaskView{StateTag: tag, ETag: `"goal_usage.` + binding + `"`}
	if prior == out.ETag {
		e.mu.Unlock()
		return out, nil
	}
	data := goalUsageView{View: "goal_usage", GoalID: id, Mode: e.db.Mode, Day: e.db.Day, Repo: steps[0].Repo, StepCount: len(steps)}
	report := reportView{Tasks: make([]reportTask, len(steps))}
	// Match the board's all-or-nothing path policy even before a first
	// call. Read the immutable plan order, never the worker queue or
	// the formatted instructions, which can also contain user text.
	checked := goalVisibility{id: slices.ContainsFunc(steps, e.outsideTaskScope)}
	var milestones [maxGoalSteps]string
	if !checked[id] {
		for i := range e.db.Goals {
			g := &e.db.Goals[i]
			if g.ID != id {
				continue
			}
			for j, step := range g.Steps {
				milestones[j] = step.Milestone
			}
			break
		}
	}
	var settled costSum
	for i, t := range steps {
		report.Tasks[i] = e.reportTaskLocked(t, checked)
		// Existing clients verify this exact ordered sum of step costs.
		data.Cost += t.Cost
		settled.add(t.Cost)
	}
	if amount := settled.value(); amount != data.Cost {
		data.SettledCost = amount
	}
	e.mu.Unlock()

	report.redactCalls(e)
	usage := report.usage()
	data.Labels = usage.Labels
	data.Tasks = make([]goalUsageTask, len(usage.Tasks))
	for i, task := range usage.Tasks {
		data.Tasks[i].usageTask = task
		if name := publicText(e.redactCredential(milestones[i])); name != privateText {
			data.Tasks[i].Milestone = name
		}
	}
	var err error
	out.Body, err = json.Marshal(data)
	return out, err
}

type usageLabel struct {
	Stage    string `json:"stage"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type usageTask struct {
	ID      string      `json:"id"`
	Repo    string      `json:"repo"`
	Created time.Time   `json:"created_at"`
	Status  string      `json:"status"`
	Cost    float64     `json:"cost_usd"`
	Calls   []usageCall `json:"agent_calls"`
}

type usagePlan struct {
	Repo      string    `json:"repo"`
	Estimated bool      `json:"estimated"`
	Call      usageCall `json:"call"`
}

type usageCall struct {
	Label          int            `json:"label"`
	Time           time.Time      `json:"time"`
	Status         string         `json:"status"`
	Cost           float64        `json:"cost_usd"`
	Input          int            `json:"input"`
	Output         int            `json:"output"`
	Read           *int           `json:"read,omitempty"`
	Write          *int           `json:"write,omitempty"`
	Estimated      bool           `json:"estimated,omitempty"`
	Fallback       bool           `json:"fallback,omitempty"`
	ReviewRejected reviewDecision `json:"review_rejected,omitempty"`
}

// Only index the public report, after both path and text redaction. Distinct
// private names that share a public label must also share its index.
func (r reportView) usage() usageView {
	out := usageView{
		View: "usage", Mode: r.Mode, Day: r.Day, Repos: r.Repos, RepoLimits: r.RepoLimits, Spent: r.Spent,
		Labels: []usageLabel{}, Tasks: make([]usageTask, len(r.Tasks)), PlanningAtCap: r.PlanningAtCap,
	}
	indices := make(map[usageLabel]int)
	call := func(c CallRecord) usageCall {
		label := usageLabel{c.Stage, c.Name, c.Provider, c.Model}
		id, ok := indices[label]
		if !ok {
			id = len(out.Labels)
			out.Labels = append(out.Labels, label)
			indices[label] = id
		}
		read, write := c.Usage.CacheCounters()
		return usageCall{
			Label: id, Time: c.Time, Status: c.Status, Cost: c.Cost,
			Input: c.Usage.Input, Output: c.Usage.Output, Read: read, Write: write,
			Estimated: c.Estimated, Fallback: c.Fallback, ReviewRejected: c.ReviewRejected,
		}
	}
	for i, task := range r.Tasks {
		calls := make([]usageCall, len(task.Calls))
		for j, c := range task.Calls {
			calls[j] = call(c)
		}
		out.Tasks[i] = usageTask{task.ID, task.Repo, task.Created, task.Status, task.Cost, calls}
	}
	if r.Planning != nil {
		plans := make([]usagePlan, len(*r.Planning))
		for i, p := range *r.Planning {
			plans[i] = usagePlan{p.Repo, p.Estimated, call(p.Call)}
		}
		out.Planning = &plans
	}
	return out
}
