package pilot

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"forgepilot/internal/forge"
)

var (
	ErrInvalidTaskQuery = errors.New("任务查询参数无效")
	ErrStaleTaskCursor  = errors.New("任务快照或查询条件已变更，请从第一页重新查询")
)

type TaskQuery struct {
	Repo, Source, Status, Label, Q string
	Archived, Paused, Sort, Cursor string
	Limit                          int
}

type taskPage struct {
	Tasks []taskSummary `json:"tasks"`
	Total int           `json:"total"`
	Limit int           `json:"limit"`
	Next  string        `json:"next_cursor"`
}

func (q *TaskQuery) normalize() error {
	if q.Limit == 0 {
		q.Limit = 25
	}
	if q.Sort == "" {
		q.Sort = "created_at"
	}
	if q.Limit < 1 || q.Limit > 100 || q.Sort != "created_at" && q.Sort != "updated_at" ||
		q.Repo != "" && !forge.ValidTarget(q.Repo, "main") ||
		q.Source != "" && !slices.Contains(modelSources, q.Source) ||
		!utf8.ValidString(q.Q) || utf8.RuneCountInString(q.Q) > 160 || strings.IndexFunc(q.Q, unicode.IsControl) >= 0 {
		return ErrInvalidTaskQuery
	}
	switch q.Status {
	case "", "queued", "running", "testing", "reviewing", "publishing", "awaiting_approval", "pr_open", "merged", "closed", "failed", "cancelled":
	default:
		return ErrInvalidTaskQuery
	}
	for _, v := range []*string{&q.Archived, &q.Paused} {
		switch *v {
		case "", "all":
			*v = "all"
		case "true", "false":
		default:
			return ErrInvalidTaskQuery
		}
	}
	if q.Label != "" {
		labels, err := normalizeTaskLabels([]string{q.Label})
		if err != nil {
			return ErrInvalidTaskQuery
		}
		q.Label = labels[0]
	}
	q.Q = strings.ToLower(strings.TrimSpace(q.Q))
	return nil
}

func (q TaskQuery) matches(e *Engine, t *Task, checked goalVisibility) bool {
	if q.Repo != "" && t.Repo != q.Repo || q.Source != "" && t.Source != q.Source ||
		q.Status != "" && t.Status != q.Status || q.Archived != "all" && t.Archived != (q.Archived == "true") ||
		q.Paused != "all" && t.Paused != (q.Paused == "true") {
		return false
	}
	if q.Label == "" && q.Q == "" {
		return true
	}
	// Redact first. Even a count or the presence of a next page must not
	// reveal a historical title or label outside the current path policy.
	title, labels, _ := e.publicTitleLabels(t, checked)
	if q.Label != "" && !slices.ContainsFunc(labels, func(s string) bool { return strings.EqualFold(s, q.Label) }) {
		return false
	}
	contains := func(s string) bool { return strings.Contains(strings.ToLower(s), q.Q) }
	return q.Q == "" || contains(title) || contains(t.ID) || contains(t.Repo) || contains(t.Source) ||
		t.Number > 0 && contains("#"+strconv.Itoa(t.Number)) || slices.ContainsFunc(labels, contains)
}

func (q TaskQuery) compare(a, b *Task) int {
	x, y := a.Created, b.Created
	if q.Sort == "updated_at" {
		x, y = a.Updated, b.Updated
	}
	if c := y.Compare(x); c != 0 {
		return c
	}
	return strings.Compare(b.ID, a.ID)
}

// Bind the last ID to a single actor, filter and engine generation. Never use
// the mutable queue position as a sort key. A cursor grants no access.
func pageCursor(id, binding string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id)) + "." + digest([]string{binding, id})
}

func (e *Engine) pageAnchor(actor AccessEntry, cursor, binding string) (*Task, error) {
	if cursor == "" {
		return nil, nil
	}
	key, hash, ok := strings.Cut(cursor, ".")
	id, err := base64.RawURLEncoding.Strict().DecodeString(key)
	if !ok || err != nil || len(id) == 0 || !accessDigest.MatchString(hash) {
		return nil, ErrInvalidTaskQuery
	}
	if pageCursor(string(id), binding) != cursor {
		return nil, ErrStaleTaskCursor
	}
	after := e.find(string(id))
	if after == nil || !actor.AllowsRepo(after.Repo) {
		return nil, ErrStaleTaskCursor
	}
	return after, nil
}

// Count all matches but retain only the best limit+1 pointers. At most
// 101 entries move on insertion. Never sort or copy the entire history.
func (q TaskQuery) keepRow(rows []*Task, t, after *Task) []*Task {
	if after != nil && q.compare(t, after) <= 0 {
		return rows
	}
	if len(rows) == cap(rows) && q.compare(rows[len(rows)-1], t) <= 0 {
		return rows
	}
	i, _ := slices.BinarySearchFunc(rows, t, q.compare)
	if len(rows) < cap(rows) {
		rows = rows[:len(rows)+1]
	}
	copy(rows[i+1:], rows[i:len(rows)-1])
	rows[i] = t
	return rows
}

func (e *Engine) taskPageLocked(actor AccessEntry, q TaskQuery, prior string) (TaskView, *taskPage, error) {
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	cursor := q.Cursor
	q.Cursor = ""
	binding := digest([]any{tag, actor.ID, q})
	checked := goalVisibility{}
	after, err := e.pageAnchor(actor, cursor, binding)
	if err != nil {
		return TaskView{}, nil, err
	}
	if after != nil && !q.matches(e, after, checked) {
		return TaskView{}, nil, ErrStaleTaskCursor
	}
	out := TaskView{StateTag: tag, ETag: `"tasks.` + digest([]string{binding, cursor}) + `"`}
	if out.ETag == prior {
		return out, nil, nil
	}

	page := &taskPage{Limit: q.Limit}
	rows := make([]*Task, 0, q.Limit+1)
	for _, t := range e.db.Tasks {
		if !actor.AllowsRepo(t.Repo) || !q.matches(e, t, checked) {
			continue
		}
		page.Total++
		rows = q.keepRow(rows, t, after)
	}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		page.Next = pageCursor(rows[len(rows)-1].ID, binding)
	}
	page.Tasks = make([]taskSummary, len(rows))
	for i, t := range rows {
		page.Tasks[i] = e.summarizeTask(t, checked)
	}
	return out, page, nil
}

func (e *Engine) QueryTasks(actor AccessEntry, q TaskQuery, prior string) (TaskView, error) {
	if err := q.normalize(); err != nil {
		return TaskView{}, err
	}
	e.mu.Lock()
	out, page, err := e.taskPageLocked(actor, q, prior)
	e.mu.Unlock()
	if err == nil && page != nil {
		out.Body, err = json.Marshal(page)
	}
	return out, err
}
