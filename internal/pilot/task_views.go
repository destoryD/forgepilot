package pilot

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

// The authorization-specific state generation matches the event stream. Each
// representation has its own cache validator, including conditional replies.
type TaskView struct {
	StateTag string
	ETag     string
	Body     []byte
}

var ErrNoTask = errors.New("找不到任务")

type dashboardView struct {
	State
	RestoreRequired bool                    `json:"restore_required"`
	RepoLimits      map[string]repoLoad     `json:"repo_limits"`
	Workers         int                     `json:"workers"`
	Running         int                     `json:"running"`
	Daily           int                     `json:"daily_limit"`
	Limit           int                     `json:"pr_limit"`
	Budget          float64                 `json:"budget_usd"`
	Repos           []string                `json:"repositories"`
	StorageFault    bool                    `json:"storage_fault"`
	Reserved        float64                 `json:"reserved_usd"`
	AttemptUSD      float64                 `json:"attempt_usd"`
	Scanners        []string                `json:"scanners"`
	Approval        bool                    `json:"require_approval"`
	Actions         map[string][]string     `json:"actions"`
	InboxEvents     []InboxEvent            `json:"inbox_events"`
	TaskEstimates   map[string]TaskEstimate `json:"task_estimates"`
}

// Keep report and list projections explicit. New fields in Task are private
// until reviewed. Neither abbreviated view constructs a full task per row.
type taskStats struct {
	ID       string    `json:"id"`
	Repo     string    `json:"repo"`
	Source   string    `json:"source"`
	Status   string    `json:"status"`
	Archived bool      `json:"archived"`
	Attempt  int       `json:"attempt"`
	Created  time.Time `json:"created_at"`
	Updated  time.Time `json:"updated_at"`
	Cost     float64   `json:"cost_usd"`
	Number   int       `json:"pr_number"`
}

func (t *Task) stats() taskStats {
	return taskStats{t.ID, t.Repo, t.Source, t.Status, t.Archived, t.Attempt, t.Created, t.Updated, t.Cost, t.Number}
}

// A running review has consumed the queued intent. Show the provenance
// from history without reintroducing an executable field into stored tasks.
func (e *Engine) visibleReviewSource(t *Task, hidden bool) sourceAttempt {
	if hidden {
		return 0
	}
	if t.Status == "running" || t.Status == "testing" || t.Status == "reviewing" {
		if a := e.openAttempt(t.ID); a != nil {
			return a.ReviewSource
		}
	}
	return t.ReviewSource
}

type taskSummary struct {
	taskStats
	Title        string        `json:"title"`
	Paused       bool          `json:"paused,omitempty"`
	Labels       []string      `json:"labels,omitempty"`
	Prioritized  bool          `json:"prioritized"`
	Max          int           `json:"max_attempts"`
	Next         time.Time     `json:"next_run"`
	PR           string        `json:"pr_url"`
	GoalID       string        `json:"goal_id,omitempty"`
	DependsOn    []string      `json:"depends_on,omitempty"`
	IssueNumber  int           `json:"issue_number,omitempty"`
	ReviewSource sourceAttempt `json:"review_source_attempt,omitempty"`
}

func (e *Engine) publicTitleLabels(t *Task, checked goalVisibility) (string, []string, bool) {
	if e.hideTaskContent(t, checked) {
		return hiddenTaskTitle, nil, true
	}
	return publicText(t.Title), publicLabels(t.Labels), false
}

// Resolve path policy and live review history while holding the engine lock.
// The detached row still needs redactText before it can be returned.
func (e *Engine) summaryRowLocked(t *Task, checked goalVisibility) taskSummary {
	hidden := e.hideTaskContent(t, checked)
	title, labels, pr := t.Title, t.Labels, t.PR
	if hidden {
		title, labels, pr = hiddenTaskTitle, nil, ""
	}
	return taskSummary{t.stats(), title, t.Paused, labels, t.Prioritized, t.Max, t.Next, pr, t.GoalID, t.DependsOn, t.IssueNumber, e.visibleReviewSource(t, hidden)}
}

func (row *taskSummary) redactText() {
	row.Title = publicText(row.Title)
	row.Labels = publicLabels(row.Labels)
	if publicText(row.PR) == privateText {
		row.PR = ""
	}
}

func (e *Engine) summarizeTask(t *Task, checked goalVisibility) taskSummary {
	row := e.summaryRowLocked(t, checked)
	row.redactText()
	return row
}

type summaryView struct {
	dashboardView
	View  string        `json:"view"`
	Tasks []taskSummary `json:"tasks"`
}

func (e *Engine) summaryLocked(actor AccessEntry) summaryView {
	view := e.dashboardLocked(actor)
	rows := make([]taskSummary, len(view.Tasks))
	checked := goalVisibility{}
	for i, t := range view.Tasks {
		rows[i] = e.summaryRowLocked(t, checked)
	}
	view.Tasks = nil
	view.RoleSpend = maps.Clone(view.RoleSpend)
	return summaryView{view, "summary", rows}
}

// The row slice belongs to this response. publicLabels copies before
// removing anything from a shared, immutable label array.
func (v summaryView) redactText() {
	for i := range v.Tasks {
		v.Tasks[i].redactText()
	}
}

type reportTask struct {
	taskStats
	Calls []CallRecord `json:"agent_calls,omitempty"`
}

type reportLedger struct {
	Spent float64 `json:"spent_usd"`
}

type reportView struct {
	Planning      *[]PlanRecord           `json:"planning_calls,omitempty"`
	PlanningAtCap bool                    `json:"planning_at_cap,omitempty"`
	View          string                  `json:"view"`
	Mode          string                  `json:"mode"`
	Day           string                  `json:"day"`
	Spent         float64                 `json:"spent_usd"`
	Repos         []string                `json:"repositories"`
	RepoLimits    map[string]reportLedger `json:"repo_limits"`
	Tasks         []reportTask            `json:"tasks"`
}

func (e *Engine) reportTaskLocked(t *Task, checked goalVisibility) reportTask {
	calls := t.Calls
	if len(calls) > 0 && e.hideTaskContent(t, checked) {
		calls = hiddenCalls(calls)
	}
	return reportTask{t.stats(), calls}
}

// Redact only the detached rows, before building any usage label dictionary.
func (report reportView) redactCalls(e *Engine) {
	cache := publicTextCache{}
	for i, task := range report.Tasks {
		report.Tasks[i].Calls = cache.calls(e, task.Calls)
	}
	if report.Planning != nil {
		for i, p := range *report.Planning {
			(*report.Planning)[i].Call = cache.call(e, p.Call)
		}
	}
}

func (e *Engine) reportLocked(actor AccessEntry) reportView {
	out := reportView{View: "report", Mode: e.db.Mode, Day: e.db.Day, Repos: []string{}, RepoLimits: map[string]reportLedger{}, Tasks: []reportTask{}}
	if e.showPlanning(actor) {
		// A running plan already occupies a history slot and may have
		// displaced an older receipt. Only settled calls are visible below.
		out.PlanningAtCap = len(e.db.Plans) >= planHistoryLimit
		plans := make([]PlanRecord, 0, len(e.db.Plans))
		for _, p := range e.db.Plans {
			if p.Call.Status != "running" {
				plans = append(plans, p.PlanRecord)
			}
		}
		out.Planning = &plans
	}
	var visible costSum
	for _, r := range e.cfg.Repos {
		if !actor.AllowsRepo(r.Name) {
			continue
		}
		if !e.disabled(r.Name) {
			out.Repos = append(out.Repos, r.Name)
		}
		spent := e.db.RepoSpend[strings.ToLower(r.Name)]
		out.RepoLimits[r.Name] = reportLedger{spent}
		visible.add(spent)
	}
	if actor.Restricted() {
		out.Spent = visible.value()
	} else {
		out.Spent = e.db.Spent
		out.Tasks = make([]reportTask, 0, len(e.db.Tasks))
	}
	checked := goalVisibility{}
	for _, t := range e.db.Tasks {
		if actor.AllowsRepo(t.Repo) {
			out.Tasks = append(out.Tasks, e.reportTaskLocked(t, checked))
		}
	}
	return out
}

func (e *Engine) showPlanning(actor AccessEntry) bool {
	return actor.Role == "admin" && !actor.Restricted() && e.db.Mode == "live"
}

// Capture a snapshot under the same mutex as the SSE generation. Labels,
// scanner choices, dependencies and file lists are replaced wholesale. Log and
// call entries are append-only. The captured slice lengths remain immutable,
// so JSON encoding does not hold up scheduling or copy historical call arrays.
func (e *Engine) StateView(actor AccessEntry, view, prior string) (TaskView, error) {
	if view == "" || view == "full" {
		tag, body, err := e.ViewFor(actor, prior)
		return TaskView{tag, tag, body}, err
	}
	reporting := view == "report" || view == "usage"
	if view != "summary" && !reporting {
		return TaskView{}, ErrInvalidTaskQuery
	}
	e.mu.Lock()
	if reporting {
		// Match TokenHistoryView. A grant can change between request
		// authentication and this snapshot, including on a conditional GET.
		current, ok := e.currentActorLocked(actor)
		if !ok {
			e.mu.Unlock()
			return TaskView{}, ErrAccountCredentials
		}
		actor = current
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	out := TaskView{StateTag: tag, ETag: `"` + view + "." + strings.Trim(tag, `"`) + `"`}
	// Global delegates and root share the same stream. Only the root
	// report includes private planning calls, so its validator must differ.
	if reporting && e.showPlanning(actor) {
		out.ETag = `"admin.` + view + "." + strings.Trim(tag, `"`) + `"`
	}
	var value any
	if prior != out.ETag {
		if view == "summary" {
			value = e.summaryLocked(actor)
		} else {
			value = e.reportLocked(actor)
		}
	}
	e.mu.Unlock()
	if value == nil {
		return out, nil
	}
	if summary, ok := value.(summaryView); ok {
		summary.redactText()
	}
	if report, ok := value.(reportView); ok {
		report.redactCalls(e)
		if view == "usage" {
			value = report.usage()
		}
	}
	var err error
	out.Body, err = json.Marshal(value)
	return out, err
}

func (e *Engine) issueGuard(t *Task) string {
	if e.db.Mode == "live" && t.Source == "issue" && t.IssueNumber > 0 && t.Number == 0 && t.JournalDigest == "" && !e.hideTaskContent(t, nil) {
		return "preflight"
	}
	return ""
}

// An unrelated task can advance the state generation while this detail stays
// unchanged. Hash only the authorized public task. Timestamps alone miss edits
// such as label changes and completions of parallel model calls.
func (e *Engine) TaskDetail(actor AccessEntry, id, prior string) (TaskView, error) {
	e.mu.Lock()
	e.day()
	t := e.find(id)
	if t == nil || !actor.AllowsRepo(t.Repo) {
		e.mu.Unlock()
		return TaskView{}, ErrNoTask
	}
	task := *e.visibleTaskPaths([]*Task{t})[0]
	review, selection := e.reviewSelectionLocked(actor, t)
	if review != nil && selection != nil && e.showPlanning(actor) {
		review.Plan = e.reviewQuotePlan(t, review, *selection)
	}
	goal, _ := e.goalContextLocked(t)
	overlap := e.overlapDetailLocked(actor, t)
	stage := e.db.Proofs[t.ID].Stage
	identity := e.identityStage(&task)
	issueGuard := e.issueGuard(t)
	queue := e.queueDetails(actor, t, selection)
	pending := e.pendingCallsLocked(actor, t)
	canCheck := (actor.Role == "admin" || actor.Role == "operator") && e.canCheckFailedPR(t, nil) && e.canSyncTaskLocked(actor, t)
	if task.JournalDigest == "" || stage == "ready" {
		stage = ""
	}
	out := TaskView{StateTag: actor.ViewTag(e.revisionPulse.tag)}
	e.mu.Unlock()
	publicTextCache{}.task(e, &task)
	// A plan can reveal the length or presence of the routing inputs.
	if task.Title == privateText || task.Description == privateText || task.Feedback == privateText {
		queue.Plan = nil
		if review != nil {
			review.Plan = nil
		}
		pending = nil
	}
	body, err := json.Marshal(struct {
		Task
		Stage            string              `json:"publication_stage,omitempty"`
		Identity         string              `json:"pr_identity,omitempty"`
		Review           *ReviewRetryQuote   `json:"review_retry,omitempty"`
		Goal             *GoalContextInfo    `json:"goal_context,omitempty"`
		Overlap          *PublicationOverlap `json:"publication_overlap,omitempty"`
		CanCheckFailedPR bool                `json:"can_check_failed_pr,omitempty"`
		IssueGuard       string              `json:"issue_guard,omitempty"`
		PendingCalls     []pendingCall       `json:"pending_calls,omitempty"`
		queueProjection
	}{task, stage, identity, review, goal, overlap, canCheck, issueGuard, pending, queue})
	if err != nil {
		return TaskView{}, err
	}
	out.ETag = actor.ViewTag(fmt.Sprintf(`"task.%x"`, sha256.Sum256(body)))
	if prior != out.ETag {
		out.Body = body
	}
	return out, nil
}
