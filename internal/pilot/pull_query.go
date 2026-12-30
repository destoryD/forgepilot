package pilot

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Each local index uses the same task visibility, ordering and cursor rules.
type LinkQuery struct {
	Repo, Status, Q, Archived, Cursor string
	Limit                             int
}

type PullQuery = LinkQuery

type linkRow struct {
	ID       string    `json:"id"`
	Repo     string    `json:"repo"`
	Title    string    `json:"title"`
	Source   string    `json:"source"`
	Status   string    `json:"status"`
	Archived bool      `json:"archived"`
	URL      string    `json:"pr_url,omitempty"`
	Issue    int       `json:"issue_number,omitempty"`
	Identity string    `json:"pr_identity,omitempty"`
	Updated  time.Time `json:"updated_at"`
	Group    string    `json:"group"`
}

type pullRow struct {
	linkRow
	Number int `json:"pr_number"`
}

type linkPage struct {
	Mode   string         `json:"mode"`
	Total  int            `json:"total"`
	Limit  int            `json:"limit"`
	Next   string         `json:"next_cursor"`
	Counts map[string]int `json:"counts"`
}

type pullPage struct {
	linkPage
	Pulls []pullRow `json:"pulls"`
}

func (e *Engine) pullTitle(t *Task) string {
	if e.containsModelCredential(t.Title) {
		return privateText
	}
	return publicText(t.Title)
}

func (e *Engine) pullGroup(t *Task) string {
	// A task paused mid-correction still owns a PR. Demo drafts have
	// no number and can only be identified by their local status.
	if e.db.Mode == "demo" && t.Status != "pr_open" || e.db.Mode == "live" && t.Number <= 0 {
		return ""
	}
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

func (e *Engine) linkRow(t *Task, group string) linkRow {
	row := linkRow{
		ID: t.ID, Repo: t.Repo, Title: e.pullTitle(t), Source: t.Source, Status: t.Status, Archived: t.Archived,
		Updated: t.Updated, Group: group, Issue: t.IssueNumber,
	}
	if e.db.Mode == "live" && t.Number > 0 {
		row.Identity = e.identityStage(t)
		canonical := "https://github.com/" + t.Repo + "/pull/" + strconv.Itoa(t.Number)
		if strings.EqualFold(t.PR, canonical) && publicText(canonical) != privateText && !e.containsModelCredential(canonical) {
			row.URL = canonical
		}
	}
	return row
}

type linkIndex struct {
	name   string
	counts map[string]int
	group  func(*Task) string
}

func (q LinkQuery) matchGroup(e *Engine, t *Task, index linkIndex, checked goalVisibility) string {
	if q.Repo != "" && q.Repo != t.Repo || q.Archived != "all" && (q.Archived == "true") != t.Archived {
		return ""
	}
	// Skip out-of-scope history before counting or matching. Never let an
	// archived title, goal sibling or unsafe URL influence result counts.
	group := index.group(t)
	if group == "" || e.hideTaskContent(t, checked) {
		return ""
	}
	if q.Q == "" {
		return group
	}
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), q.Q) }
	if has(t.ID) || has(t.Repo) || index.name == "pulls" && has(t.Source) || has(e.pullTitle(t)) ||
		t.Number > 0 && has("#"+strconv.Itoa(t.Number)) || t.IssueNumber > 0 && has("#"+strconv.Itoa(t.IssueNumber)) {
		return group
	}
	return ""
}

func (e *Engine) linkPageLocked(actor AccessEntry, q LinkQuery, order TaskQuery, index linkIndex, prior string) (TaskView, any, error) {
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		return TaskView{}, nil, ErrAccountCredentials
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	cursor := q.Cursor
	q.Cursor = ""
	binding := digest([]any{index.name, tag, actor.ID, q})
	after, err := e.pageAnchor(actor, cursor, binding)
	if err != nil {
		return TaskView{}, nil, err
	}
	checked := goalVisibility{}
	if after != nil {
		group := q.matchGroup(e, after, index, checked)
		if group == "" || q.Status != "all" && group != q.Status {
			return TaskView{}, nil, ErrStaleTaskCursor
		}
	}
	out := TaskView{StateTag: tag, ETag: `"` + index.name + "." + digest([]string{binding, cursor}) + `"`}
	if prior == out.ETag {
		return out, nil, nil
	}
	page := linkPage{Mode: e.db.Mode, Limit: q.Limit, Counts: index.counts}
	rows := make([]*Task, 0, q.Limit+1)
	for _, t := range e.db.Tasks {
		if !actor.AllowsRepo(t.Repo) {
			continue
		}
		group := q.matchGroup(e, t, index, checked)
		if group == "" {
			continue
		}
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
	if index.name == "issues" {
		return out, e.issuePage(page, rows), nil
	}
	pulls := make([]pullRow, len(rows))
	for i, t := range rows {
		pulls[i] = pullRow{e.linkRow(t, index.group(t)), t.Number}
	}
	return out, pullPage{page, pulls}, nil
}

func (e *Engine) QueryPulls(actor AccessEntry, q PullQuery, prior string) (TaskView, error) {
	return e.queryLinks(actor, q, prior, linkIndex{
		name: "pulls", group: e.pullGroup,
		counts: map[string]int{"all": 0, "tracking": 0, "attention": 0, "closed": 0, "merged": 0},
	})
}

func (e *Engine) queryLinks(actor AccessEntry, q LinkQuery, prior string, index linkIndex) (TaskView, error) {
	if q.Status == "" {
		q.Status = "all"
	}
	if _, ok := index.counts[q.Status]; !ok {
		return TaskView{}, ErrInvalidTaskQuery
	}
	order := TaskQuery{Repo: q.Repo, Q: q.Q, Archived: q.Archived, Limit: q.Limit, Sort: "updated_at"}
	if err := order.normalize(); err != nil {
		return TaskView{}, err
	}
	q.Q, q.Archived, q.Limit = order.Q, order.Archived, order.Limit
	e.mu.Lock()
	v, page, err := e.linkPageLocked(actor, q, order, index, prior)
	e.mu.Unlock()
	if err == nil && page != nil {
		v.Body, err = json.Marshal(page)
	}
	return v, err
}
