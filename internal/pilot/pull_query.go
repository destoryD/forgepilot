package pilot

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// This query indexes local task records only. A task paused mid-correction
// still owns a PR, even though its workflow status is no longer pr_open.
type PullQuery struct {
	Repo, Status, Q, Archived, Cursor string
	Limit                             int
}

type pullRow struct {
	ID       string    `json:"id"`
	Repo     string    `json:"repo"`
	Title    string    `json:"title"`
	Source   string    `json:"source"`
	Status   string    `json:"status"`
	Archived bool      `json:"archived"`
	Number   int       `json:"pr_number"`
	URL      string    `json:"pr_url,omitempty"`
	Issue    int       `json:"issue_number,omitempty"`
	Identity string    `json:"pr_identity,omitempty"`
	Updated  time.Time `json:"updated_at"`
	Group    string    `json:"group"`
}

type pullPage struct {
	Mode   string         `json:"mode"`
	Total  int            `json:"total"`
	Limit  int            `json:"limit"`
	Next   string         `json:"next_cursor"`
	Counts map[string]int `json:"counts"`
	Pulls  []pullRow      `json:"pulls"`
}

func (e *Engine) pullTitle(t *Task) string {
	if e.containsModelCredential(t.Title) {
		return privateText
	}
	return publicText(t.Title)
}

func (e *Engine) pullGroup(t *Task) string {
	switch t.Status {
	case "closed", "merged":
		return t.Status
	case "pr_open":
		if e.db.Mode == "demo" || e.db.Bindings[t.ID].valid() {
			return "tracking"
		}
	}
	return "attention"
}

func (e *Engine) pullRow(t *Task) pullRow {
	row := pullRow{
		ID: t.ID, Repo: t.Repo, Title: e.pullTitle(t), Source: t.Source, Status: t.Status, Archived: t.Archived,
		Updated: t.Updated, Group: e.pullGroup(t), Number: t.Number, Issue: t.IssueNumber,
	}
	if e.db.Mode == "live" {
		row.Identity = e.identityStage(t)
		canonical := "https://github.com/" + t.Repo + "/pull/" + strconv.Itoa(t.Number)
		if strings.EqualFold(t.PR, canonical) && publicText(canonical) != privateText && !e.containsModelCredential(canonical) {
			row.URL = canonical
		}
	}
	return row
}

func (q PullQuery) matches(e *Engine, t *Task, checked goalVisibility) bool {
	if q.Repo != "" && q.Repo != t.Repo || q.Archived != "all" && (q.Archived == "true") != t.Archived {
		return false
	}
	if e.db.Mode == "demo" && t.Status != "pr_open" || e.db.Mode == "live" && t.Number <= 0 {
		return false
	}
	// Skip out-of-scope history before counting or matching. Never let an
	// archived title, goal sibling or unsafe URL influence result counts.
	if e.hideTaskContent(t, checked) {
		return false
	}
	if q.Q == "" {
		return true
	}
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), q.Q) }
	return has(t.ID) || has(t.Repo) || has(t.Source) || has(e.pullTitle(t)) ||
		t.Number > 0 && has("#"+strconv.Itoa(t.Number)) || t.IssueNumber > 0 && has("#"+strconv.Itoa(t.IssueNumber))
}

func (e *Engine) pullPageLocked(actor AccessEntry, q PullQuery, order TaskQuery, prior string) (TaskView, *pullPage, error) {
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		return TaskView{}, nil, ErrAccountCredentials
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	cursor := q.Cursor
	q.Cursor = ""
	binding := digest([]any{"pulls", tag, actor.ID, q})
	after, err := e.pageAnchor(actor, cursor, binding)
	if err != nil {
		return TaskView{}, nil, err
	}
	checked := goalVisibility{}
	if after != nil && (!q.matches(e, after, checked) || q.Status != "all" && e.pullGroup(after) != q.Status) {
		return TaskView{}, nil, ErrStaleTaskCursor
	}
	out := TaskView{StateTag: tag, ETag: `"pulls.` + digest([]string{binding, cursor}) + `"`}
	if prior == out.ETag {
		return out, nil, nil
	}
	page := &pullPage{Mode: e.db.Mode, Limit: q.Limit, Counts: map[string]int{"all": 0, "tracking": 0, "attention": 0, "closed": 0, "merged": 0}}
	rows := make([]*Task, 0, q.Limit+1)
	for _, t := range e.db.Tasks {
		if !actor.AllowsRepo(t.Repo) || !q.matches(e, t, checked) {
			continue
		}
		group := e.pullGroup(t)
		page.Counts["all"]++
		page.Counts[group]++
		if q.Status == "all" || q.Status == group {
			rows = order.keepRow(rows, t, after)
		}
	}
	page.Total = page.Counts[q.Status]
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		page.Next = pageCursor(rows[len(rows)-1].ID, binding)
	}
	page.Pulls = make([]pullRow, len(rows))
	for i, t := range rows {
		page.Pulls[i] = e.pullRow(t)
	}
	return out, page, nil
}

func (e *Engine) QueryPulls(actor AccessEntry, q PullQuery, prior string) (TaskView, error) {
	switch q.Status {
	case "":
		q.Status = "all"
	case "all", "tracking", "attention", "merged", "closed":
	default:
		return TaskView{}, ErrInvalidTaskQuery
	}
	order := TaskQuery{Repo: q.Repo, Q: q.Q, Archived: q.Archived, Limit: q.Limit, Sort: "updated_at"}
	if err := order.normalize(); err != nil {
		return TaskView{}, err
	}
	q.Q, q.Archived, q.Limit = order.Q, order.Archived, order.Limit
	e.mu.Lock()
	v, page, err := e.pullPageLocked(actor, q, order, prior)
	e.mu.Unlock()
	if err == nil && page != nil {
		v.Body, err = json.Marshal(page)
	}
	return v, err
}
