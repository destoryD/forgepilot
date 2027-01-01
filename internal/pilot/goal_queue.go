package pilot

import (
	"errors"
	"slices"
	"strings"
	"time"
)

type GoalQueueRequest struct {
	GoalID   string   `json:"goal_id"`
	Revision string   `json:"revision"`
	Action   string   `json:"action"`
	IDs      []string `json:"ids"`
}

var (
	ErrGoalQueueFormat      = errors.New("请提供目标、排队版本、操作和不重复的步骤任务编号")
	ErrGoalQueueForbidden   = errors.New("无权操作所选目标或步骤")
	ErrGoalQueueStale       = errors.New("目标排队状态已变化，请刷新后重新选择步骤")
	ErrGoalQueueUnavailable = errors.New("无法保存目标排队操作，请检查数据存储并重新加载")
)

func goalQueueID(id string) bool {
	return len(id) == 16 && strings.Trim(id, "0123456789abcdef") == ""
}

// Reuse the deployment/version binding across rows. Queue controls expire
// with the session, settings or this process, not on an unrelated task log.
func (e *Engine) goalQueueScopeLocked(actor AccessEntry) string {
	if e.fault != nil || (actor.Role != "admin" && actor.Role != "operator") {
		return ""
	}
	var version uint64
	if e.db.Settings != nil {
		version = e.db.Settings.Version
	}
	return digest([]any{"goal.queue", e.started, version, actor.ID, actor.sessionID, actor.Role,
		actor.Scope, actor.Repositories, e.db.Paused, e.db.needsReview()})
}

// Only called for a visible, enabled goal whose complete path scope was
// checked under the same lock. No task contents or publication IDs are sent.
func (e *Engine) goalQueueLocked(tasks []*Task, scope string, steps []GoalStepProgress) string {
	type row struct {
		ID, Status, Journal                     string
		Updated, Next                           time.Time
		Attempt                                 int
		Paused, Priority, Archived, Publication bool
		Actions                                 []string
	}
	rows := make([]row, len(tasks))
	checked := goalVisibility{tasks[0].GoalID: false}
	available := false
	for i, t := range tasks {
		_, pending := e.db.Pending[t.ID]
		r := row{ID: t.ID, Status: t.Status, Journal: t.JournalDigest, Updated: t.Updated, Next: t.Next,
			Attempt: t.Attempt, Paused: t.Paused, Priority: t.Prioritized, Archived: t.Archived, Publication: pending}
		if t.Status == "queued" {
			for _, action := range []string{"pause", "resume", "prioritize"} {
				if action == "prioritize" && t.Prioritized {
					continue
				}
				if e.checkAction(t, action, checked) == nil {
					r.Actions = append(r.Actions, action)
				}
			}
			if len(r.Actions) > 0 {
				steps[i].QueueActions = r.Actions
				steps[i].QueuePublication = pending
				available = true
			}
		}
		rows[i] = r
	}
	if !available {
		return ""
	}
	return digest([]any{scope, tasks[0].GoalID, rows})
}

func (e *Engine) UpdateGoalQueue(actor AccessEntry, req GoalQueueRequest) (int, error) {
	switch req.Action {
	case "pause", "resume", "prioritize":
	default:
		return 0, ErrGoalQueueFormat
	}
	if !goalQueueID(req.GoalID) || !accessDigest.MatchString(req.Revision) || len(req.IDs) == 0 || len(req.IDs) > maxGoalSteps {
		return 0, ErrGoalQueueFormat
	}
	selected := make(map[string]*Task, len(req.IDs))
	for _, id := range req.IDs {
		if _, dup := selected[id]; dup || !goalQueueID(id) {
			return 0, ErrGoalQueueFormat
		}
		selected[id] = nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return 0, ErrGoalQueueUnavailable
	}
	a, ok := e.currentActorLocked(actor)
	if !ok {
		return 0, ErrAccountCredentials
	}
	scope := e.goalQueueScopeLocked(a)
	tasks := e.goalSteps[req.GoalID]
	if scope == "" || len(tasks) == 0 || !a.AllowsRepo(tasks[0].Repo) || !actor.AllowsRepo(tasks[0].Repo) ||
		slices.ContainsFunc(tasks, e.outsideTaskScope) {
		return 0, ErrGoalQueueForbidden
	}
	// Traverse the canonical step order, never the caller's ordering.
	ids := make([]string, 0, len(req.IDs))
	for _, task := range tasks {
		if _, ok := selected[task.ID]; ok {
			selected[task.ID] = task
			ids = append(ids, task.ID)
		}
	}
	if len(ids) != len(req.IDs) {
		return 0, ErrGoalQueueForbidden
	}
	repo, ok := e.cfg.repo(tasks[0].Repo)
	if !ok || repo.Base != tasks[0].Base || e.disabled(repo.Name) {
		return 0, ErrGoalQueueStale
	}
	steps := make([]GoalStepProgress, len(tasks))
	if e.goalQueueLocked(tasks, scope, steps) != req.Revision {
		return 0, ErrGoalQueueStale
	}
	for i, t := range tasks {
		if selected[t.ID] != nil && !slices.Contains(steps[i].QueueActions, req.Action) {
			return 0, ErrGoalQueueStale
		}
	}
	err := e.commitBatchLocked(ids, req.Action, selected, func() error {
		return e.saveAccess(e.accessCopy(), a, "goals."+req.Action, req.GoalID)
	})
	if err != nil {
		return 0, ErrGoalQueueUnavailable
	}
	return len(ids), nil
}
