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
		if fileScanner(t.Source) && len(t.PathInfo.Origin) == 0 && t.Diff != "" {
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

// Every public projection and search predicate must see the same redaction.
func (e *Engine) hideTaskContent(t *Task) bool {
	r, ok := e.cfg.repo(t.Repo)
	return !ok || !taskPathsAllowed(r, t)
}

// Work only on the authenticated task selection. Never erase private
// recovery data or change task identity while preparing the HTTP projection.
func (e *Engine) visibleTaskPaths(tasks []*Task) []*Task {
	out := slices.Clone(tasks)
	for i, t := range tasks {
		hidden := e.hideTaskContent(t)
		if !hidden && t.PathInfo.Scope == "" && len(t.PathInfo.Origin) == 0 && len(t.PathInfo.Published) == 0 && t.Repetition == (repeatState{}) {
			continue
		}
		item := *t
		item.PathInfo = taskPathInfo{}
		item.Repetition = repeatState{}
		if hidden {
			item.Title = hiddenTaskTitle
			item.Description, item.Feedback, item.Diff, item.Summary = "", "", "", ""
			item.Files, item.Logs, item.Labels = nil, nil, nil
			item.Error = errTaskPathScope.Error()
		}
		out[i] = &item
	}
	return out
}
