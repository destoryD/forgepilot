package pilot

import "time"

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
