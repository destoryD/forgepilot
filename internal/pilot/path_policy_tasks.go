package pilot

import (
	"errors"
	"slices"
)

// Files is overwritten by each new proposal. Retain the original discovery
// targets and the last published tree's changed paths separately. Rebuilding
// a PR from the base can otherwise silently undo a now-excluded earlier edit.
type taskPathInfo struct {
	Origin    []string `json:"origin,omitempty"`
	Published []string `json:"published,omitempty"`
	Scope     string   `json:"scope,omitempty"`
}

var errTaskPathScope = errors.New("仓库路径范围已变更，已停止处理旧任务，请核对授权后重新创建")

func (p taskPathInfo) valid() bool {
	if len(p.Origin) > 2 || len(p.Published) > 50 || p.Scope != "" && (len(p.Scope) != 64 || !knowledgeSHA.MatchString(p.Scope)) {
		return false
	}
	for _, paths := range [][]string{p.Origin, p.Published} {
		for _, name := range paths {
			if !safeName(name) {
				return false
			}
		}
	}
	return true
}

func changedPathScope(r Repo, t *Task) bool {
	if t.PathInfo.Scope == "" {
		return len(r.ExcludePaths) > 0
	}
	return t.PathInfo.Scope != indexScope(r)
}

func taskPathsAllowed(r Repo, t *Task) bool {
	if r.Name != t.Repo || r.Base != t.Base || len(t.Files) > 50 {
		return false
	}
	if fileScanner(t.Source) && len(t.PathInfo.Origin) == 0 && t.Diff == "" && len(t.Files) > 2 {
		return false
	}
	for _, files := range [][]string{t.Files, t.PathInfo.Origin, t.PathInfo.Published} {
		for _, p := range files {
			if !allowed(r, p) {
				return false
			}
		}
	}
	if len(r.ExcludePaths) > 0 {
		// Legacy records lack the original source or previous PR identity.
		// Do not infer those paths from a different, newer draft.
		if fileScanner(t.Source) && len(t.PathInfo.Origin) == 0 && (t.Diff != "" || t.Number > 0) {
			return false
		}
		if t.Number > 0 && t.Status != "pr_open" && len(t.PathInfo.Published) == 0 {
			return false
		}
		// The verified sandbox input itself has changed. A queued journal
		// cannot be silently regenerated after an uncertain external write.
		if t.JournalDigest != "" && changedPathScope(r, t) {
			return false
		}
	}
	return true
}

const hiddenTaskTitle = "旧任务 · 路径范围已变更"

// A goal's description and title are copied into every member's instruction.
// The reverse index has at most 24 contiguous entries per validated goal.
// Cache decisions only for one read or admission pass under the engine lock.
type goalVisibility map[string]bool

func (e *Engine) outsideTaskScope(t *Task) bool {
	r, ok := e.cfg.repo(t.Repo)
	return !ok || !taskPathsAllowed(r, t) || namesExcludedPath(r, t.Title) || namesExcludedPath(r, t.Description)
}

func (e *Engine) hiddenGoal(id string, checked goalVisibility) bool {
	if id == "" {
		return false
	}
	if blocked, found := checked[id]; found {
		return blocked
	}
	g := Goal{ID: id}
	blocked := false
	for i := range maxGoalSteps {
		t := e.goalTasks[g.taskID(i)]
		if t == nil {
			break
		}
		if e.outsideTaskScope(t) {
			blocked = true
			break
		}
	}
	if checked != nil {
		checked[id] = blocked
	}
	return blocked
}

// Every public projection and search predicate must see the same redaction.
func (e *Engine) hideTaskContent(t *Task, checked goalVisibility) bool {
	if t.GoalID != "" && e.goalTasks[t.ID] == t {
		return e.hiddenGoal(t.GoalID, checked)
	}
	return e.outsideTaskScope(t)
}

// A rejected repair can disappear from the current PR's files while its
// test output remains in the task log. Unlike attempt cards, free-form
// events have no reliable attempt or path binding. Check before searching
// or displaying them, without removing the original records or charges.
func (e *Engine) visibleTaskLogs(t *Task) []Event {
	if t.Number == 0 || len(t.Logs) == 0 {
		return t.Logs
	}
	r, ok := e.cfg.repo(t.Repo)
	history := e.db.History[t.ID]
	if !ok || len(history) == 0 && (t.Attempt > 1 || changedPathScope(r, t)) {
		return nil
	}
	for _, a := range history {
		if a.Hidden && len(a.Files) == 0 || slices.ContainsFunc(a.Files, func(path string) bool { return !allowed(r, path) }) {
			return nil
		}
	}
	// A newer proposal updates the task's scope fingerprint. It cannot
	// vouch for earlier, now-evicted repairs. The dispatch event and its
	// attempt share the exact start timestamp, even after a restart.
	if len(history) != 0 && history[0].Attempt > 1 {
		for i, entry := range slices.Backward(t.Logs) {
			if entry.Time.Equal(history[0].Started) {
				return t.Logs[i:]
			}
		}
		return nil
	}
	return t.Logs
}

// Work only on the authenticated task selection. Never erase private
// recovery data or change task identity while preparing the HTTP projection.
func (e *Engine) visibleTaskPaths(tasks []*Task) []*Task {
	out := slices.Clone(tasks)
	checked := goalVisibility{}
	for i, t := range tasks {
		hidden := e.hideTaskContent(t, checked)
		item := *t
		item.PathInfo = taskPathInfo{}
		item.Repetition = repeatState{}
		item.ReviewStop = ""
		item.ReviewSource = e.visibleReviewSource(t, hidden)
		if hidden {
			item.ManualRepair = false
			item.Title = hiddenTaskTitle
			item.Description, item.Feedback, item.Diff, item.Summary = "", "", "", ""
			item.Files, item.Logs, item.Labels = nil, nil, nil
			item.Calls = hiddenCalls(item.Calls)
			item.PR, item.Head, item.Branch, item.JournalDigest, item.Key, item.Base = "", "", "", "", "", ""
			item.Error = errTaskPathScope.Error()
		} else {
			item.Logs = e.visibleTaskLogs(t)
		}
		out[i] = &item
	}
	return out
}
