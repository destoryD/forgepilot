package pilot

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"forgepilot/internal/forge"
)

var ErrLogBusy = errors.New("运行日志查询繁忙，请稍后刷新")
var ErrInvalidLogQuery = errors.New("日志查询参数无效，请检查任务编号、日志类型和筛选条件")

type LogQuery struct {
	Repo, Task, Agent, Kind, Q, Cursor string
	Limit                              int
}

type logEvent struct {
	ReviewRejected   bool      `json:"review_rejected,omitempty"`
	GoalContextFiles int       `json:"goal_context_files,omitempty"`
	RateLimitRetries int       `json:"rate_limit_retries,omitempty"`
	Time             time.Time `json:"time"`
	Task             string    `json:"task"`
	Repo             string    `json:"repo"`
	Title            string    `json:"title"`
	Kind             string    `json:"kind"`
	Message          string    `json:"message"`
	Agent            string    `json:"agent,omitempty"`
	Model            string    `json:"model,omitempty"`
	Provider         string    `json:"provider,omitempty"`
	Status           string    `json:"status,omitempty"`
	Duration         *int64    `json:"duration_ms,omitempty"`
	Cost             *float64  `json:"cost_usd,omitempty"`
	Estimated        bool      `json:"estimated,omitempty"`
}
type logPage struct {
	Events []logEvent `json:"events"`
	Total  int        `json:"total"`
	Limit  int        `json:"limit"`
	Next   string     `json:"next_cursor"`
}

func (q *LogQuery) normalize() error {
	if q.Limit == 0 {
		q.Limit = 25
	}
	q.Task = strings.ToLower(q.Task)
	if q.Repo != "" && !forge.ValidTarget(q.Repo, "main") ||
		q.Task != "" && (len(q.Task) < 4 || len(q.Task) > 16 || strings.Trim(q.Task, "0123456789abcdef") != "") ||
		q.Limit < 1 || q.Limit > 100 || !slices.Contains([]string{"", "log", "call"}, q.Kind) ||
		q.Kind == "log" && q.Agent != "" || !utf8.ValidString(q.Q) || !utf8.ValidString(q.Agent) ||
		utf8.RuneCountInString(q.Q) > 160 || utf8.RuneCountInString(q.Agent) > 64 ||
		strings.IndexFunc(q.Q+q.Agent, unicode.IsControl) >= 0 || len(q.Cursor) > 768 {
		return ErrInvalidLogQuery
	}
	q.Q = strings.ToLower(strings.TrimSpace(q.Q))
	q.Agent = strings.ToLower(strings.TrimSpace(q.Agent))
	return nil
}

// Task histories are append-only with a moving lower bound. Capture the
// current slice headers under the scheduler lock. Never retain task pointers
// or scan/sort individual event messages while blocking queue mutations.
type logSource struct {
	id, repo, title string
	logs            []Event
	calls           []CallRecord
	keyMatch        bool
}

type logPosition struct {
	Time  time.Time
	Task  string
	Kind  string
	Index int
}

type logRow struct {
	logPosition
	source *logSource
}

func compareLog(a, b logRow) int {
	return cmp.Or(b.Time.Compare(a.Time), strings.Compare(b.Task, a.Task), strings.Compare(b.Kind, a.Kind), cmp.Compare(b.Index, a.Index))
}

func (p logPosition) cursor(binding string) string {
	raw, _ := json.Marshal(p)
	return pageCursor(string(raw), binding)
}

func logAnchor(cursor, binding string) (logRow, error) {
	var row logRow
	if cursor == "" {
		return row, nil
	}
	encoded, hash, ok := strings.Cut(cursor, ".")
	b, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if !ok || err != nil || !accessDigest.MatchString(hash) || json.Unmarshal(b, &row.logPosition) != nil ||
		row.Task == "" || row.Index < 0 || (row.Kind != "log" && row.Kind != "call") {
		return row, ErrInvalidLogQuery
	}
	if row.cursor(binding) != cursor {
		return row, ErrStaleTaskCursor
	}
	return row, nil
}

func (e *Engine) logText(s string) string {
	if s == "" {
		return ""
	}
	if safe := attemptText(e.redactCredential(s)); safe != "" {
		return safe
	}
	return privateText
}
func (r logRow) event(engine *Engine) logEvent {
	s := r.source
	e := logEvent{Time: r.Time, Task: r.Task, Repo: s.repo, Title: s.title, Kind: r.Kind}
	if r.Kind == "log" {
		e.Message = engine.logText(s.logs[r.Index].Message)
		return e
	}
	call := s.calls[r.Index]
	e.Agent, e.Provider, e.Model = engine.logText(call.Name), engine.logText(call.Provider), engine.logText(call.Model)
	e.Status = engine.logText(call.Status)
	e.Duration, e.Cost = &call.Duration, &call.Cost
	e.Estimated = call.Estimated
	e.ReviewRejected = bool(call.ReviewRejected)
	e.RateLimitRetries = int(call.RateLimitRetries)
	e.GoalContextFiles = int(call.GoalContextFiles)
	if call.Estimated && call.Usage.Input == 0 && call.Usage.Output == 0 {
		e.Duration = nil
	}
	e.Message = callLogMessage(call)
	return e
}

func callLogMessage(call CallRecord) string {
	stage := "模型调用"
	switch call.Stage {
	case "plan":
		stage = "规划"
	case "code":
		stage = "编写"
	case "review":
		stage = "审查"
	}
	msg := fmt.Sprintf("第 %d 轮 · %s", call.Attempt, stage)
	if call.Fallback {
		msg += " · 备用模型"
	}
	if call.ReviewRejected {
		msg += " · 审查要求修改"
	}
	if call.GoalContextFiles > 0 {
		msg += fmt.Sprintf(" · 前置任务文件 %d 个", call.GoalContextFiles)
	}
	if call.RateLimitRetries > 0 {
		msg += fmt.Sprintf(" · 限流重试 %d 次", call.RateLimitRetries)
	}
	return msg
}

// The same model IDs and stage messages can occur thousands of times.
// Cache only within one authorized read. Searches, including counts, are
// evaluated on the same redacted representation as the response.
type logMatcher struct {
	engine *Engine
	query  LogQuery
	folded map[string]string
}

func (m logMatcher) fold(raw string) string {
	if text, ok := m.folded[raw]; ok {
		return text
	}
	text := strings.ToLower(m.engine.logText(raw))
	if len(m.folded) < 256 && len(raw) <= 512 {
		m.folded[raw] = text
	}
	return text
}

func (m logMatcher) matches(row logRow) bool {
	q, s := m.query, row.source
	if row.Kind == "log" {
		return s.keyMatch || strings.Contains(m.fold(s.logs[row.Index].Message), q.Q)
	}
	c := s.calls[row.Index]
	if q.Agent != "" && m.fold(c.Name) != q.Agent {
		return false
	}
	if s.keyMatch {
		return true
	}
	return strings.Contains(m.fold(c.Name), q.Q) || strings.Contains(m.fold(c.Model), q.Q) ||
		strings.Contains(m.fold(c.Provider), q.Q) || strings.Contains(m.fold(c.Status), q.Q) ||
		strings.Contains(callLogMessage(c), q.Q)
}

func (e *Engine) QueryLogs(ctx context.Context, actor AccessEntry, q LogQuery, prior string) (TaskView, error) {
	if err := q.normalize(); err != nil {
		return TaskView{}, err
	}
	e.mu.Lock()
	if e.logReaders >= 2 {
		e.mu.Unlock()
		return TaskView{}, ErrLogBusy
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	cursor := q.Cursor
	q.Cursor = ""
	binding := digest([]any{"logs-v1", actor.ID, tag, q})
	anchor, err := logAnchor(cursor, binding)
	if err != nil {
		e.mu.Unlock()
		return TaskView{}, err
	}
	out := TaskView{StateTag: tag, ETag: `"logs.` + digest([]string{binding, cursor}) + `"`}
	if out.ETag == prior {
		e.mu.Unlock()
		return out, nil
	}
	var sources []logSource
	checked := goalVisibility{}
	for _, t := range e.db.Tasks {
		if ctx.Err() != nil {
			e.mu.Unlock()
			return TaskView{}, ctx.Err()
		}
		if !actor.AllowsRepo(t.Repo) || q.Repo != "" && q.Repo != t.Repo ||
			q.Task != "" && !strings.HasPrefix(t.ID, q.Task) || e.hideTaskContent(t, checked) {
			continue
		}
		sources = append(sources, logSource{id: t.ID, repo: t.Repo, title: t.Title, logs: e.visibleTaskLogs(t), calls: t.Calls})
	}
	e.logReaders++
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.logReaders--; e.mu.Unlock() }()
	page := logPage{Limit: q.Limit}
	rows := make([]logRow, 0, q.Limit+1)
	matcher := logMatcher{engine: e, query: q, folded: make(map[string]string)}
	accept := func(row logRow) {
		if !matcher.matches(row) {
			return
		}
		page.Total++
		if cursor != "" && compareLog(row, anchor) <= 0 {
			return
		}
		if len(rows) == cap(rows) && compareLog(rows[len(rows)-1], row) <= 0 {
			return
		}
		i, _ := slices.BinarySearchFunc(rows, row, compareLog)
		if len(rows) < cap(rows) {
			rows = rows[:len(rows)+1]
		}
		copy(rows[i+1:], rows[i:len(rows)-1])
		rows[i] = row
	}
	for i := range sources {
		if err := ctx.Err(); err != nil {
			return TaskView{}, err
		}
		s := &sources[i]
		s.title = e.logText(s.title)
		s.keyMatch = q.Q == "" || strings.Contains(s.id, q.Q) || strings.Contains(strings.ToLower(s.repo), q.Q) || strings.Contains(strings.ToLower(s.title), q.Q)
		if q.Kind != "call" && q.Agent == "" {
			for j, entry := range s.logs {
				accept(logRow{logPosition{entry.Time, s.id, "log", j}, s})
			}
		}
		if q.Kind != "log" {
			for j := range s.calls {
				accept(logRow{logPosition{s.calls[j].Time, s.id, "call", j}, s})
			}
		}
	}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		page.Next = rows[len(rows)-1].cursor(binding)
	}
	page.Events = make([]logEvent, len(rows))
	for i, row := range rows {
		page.Events[i] = row.event(e)
	}
	out.Body, err = json.Marshal(page)
	return out, err
}
