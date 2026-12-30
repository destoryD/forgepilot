package pilot

import (
	"encoding/json"
	"errors"
	"slices"

	"forgepilot/internal/agent"
)

const maxGoalContext = 8

type goalFileCount uint8

var errGoalContextLimit = errors.New("长期目标的前置文件数量须为 0 至 8 的整数，0 表示关闭")

func (v *goalFileCount) UnmarshalJSON(raw []byte) error {
	var n *int
	if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 || *n > maxGoalContext {
		return errGoalContextLimit
	}
	*v = goalFileCount(*n)
	return nil
}

// Validate both active overrides and inactive history during offline checks.
// Old schemas must not silently acquire a new policy during migration.
func (s *State) validateWorkflowFields() error {
	if s.Settings == nil {
		return nil
	}
	check := func(f fields) error {
		raw, ok := f["workflow"]
		if !ok {
			return nil
		}
		var w struct {
			Scan                workflowScanLimit `json:"scan_limit"`
			Pause               json.RawMessage   `json:"pause_review_failure"`
			Files               json.RawMessage   `json:"goal_context_files"`
			ManualUnexplainedCI json.RawMessage   `json:"manual_unexplained_ci"`
		}
		if json.Unmarshal(raw, &w) != nil {
			return errors.New("invalid stored workflow")
		}
		if err := checkManualCIFlag(w.ManualUnexplainedCI, new(bool)); err != nil {
			return err
		}
		var flag reviewPause
		if w.Pause != nil && (s.Schema < 9 || json.Unmarshal(w.Pause, &flag) != nil) {
			return errReviewStorage
		}
		var count goalFileCount
		if w.Files != nil && (s.Schema < 9 || json.Unmarshal(w.Files, &count) != nil) {
			return errGoalContextLimit
		}
		return nil
	}
	if err := check(s.Settings.Values); err != nil {
		return err
	}
	for _, v := range s.Settings.History {
		if err := check(v.Values); err != nil {
			return err
		}
	}
	return nil
}

// The preview describes previously published paths, not a live repository
// read. The worker independently intersects the complete list with its own
// snapshot. It never forwards historical content or remote feedback.
type GoalContextInfo struct {
	Limit        int      `json:"limit"`
	Dependencies int      `json:"dependencies"`
	Completed    int      `json:"completed"`
	Candidates   int      `json:"candidates"`
	Paths        []string `json:"paths"`
}

// Intersect the frozen path list with the already filtered current tree.
// Missing, binary or deleted paths do not consume a slot.
func (t Task) currentGoalPaths(files map[string]string) []string {
	if len(t.goalPaths) == 0 || t.dispatch == nil || t.dispatch.Workflow == nil {
		return nil
	}
	limit := int(t.dispatch.Workflow.GoalContextFiles)
	if limit == 0 {
		return nil
	}
	var result []string
	for _, name := range t.goalPaths {
		if body, ok := files[name]; ok && agent.ContextFileEligible(name, body) {
			result = append(result, name)
			if len(result) >= limit {
				break
			}
		}
	}
	return result
}

// Caller holds Engine.mu. Interleave the direct dependencies in plan order
// so one large PR does not monopolize the bounded preview. Each published
// path list has at most 50 entries, each goal at most 24 steps.
func (e *Engine) goalContextLocked(t *Task) (*GoalContextInfo, []string) {
	if e.cfg.Workflow == nil || e.cfg.Workflow.GoalContextFiles == 0 || t.Source != "goal" ||
		e.db.Mode != "live" || len(t.DependsOn) == 0 || t.GoalID == "" || e.goalTasks[t.ID] != t ||
		e.db.needsReview() || e.disabled(t.Repo) || e.hideTaskContent(t, nil) {
		return nil, nil
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || r.Base != t.Base {
		return nil, nil
	}
	scope := indexScope(r)
	view := &GoalContextInfo{Limit: int(e.cfg.Workflow.GoalContextFiles), Dependencies: len(t.DependsOn)}
	rows := make([][]string, 0, len(t.DependsOn))
	longest := 0
	for _, id := range t.DependsOn {
		parent := e.goalTasks[id]
		if parent == nil || parent.GoalID != t.GoalID || parent.Base != t.Base || parent.Repo != t.Repo {
			return nil, nil
		}
		if !e.goalDone(parent) {
			continue
		}
		view.Completed++
		if parent.PathInfo.Scope != scope || e.identityStage(parent) != "verified" {
			continue
		}
		var row []string
		for _, name := range parent.PathInfo.Published {
			if allowed(r, name) && !attemptSensitive.MatchString(name) && !e.containsModelCredential(name) {
				row = append(row, name)
			}
		}
		slices.Sort(row)
		row = slices.Compact(row)
		longest = max(longest, len(row))
		rows = append(rows, row)
	}
	paths := make([]string, 0)
	seen := map[string]bool{}
	for i := 0; i < longest; i++ {
		for _, row := range rows {
			if i >= len(row) || seen[row[i]] {
				continue
			}
			seen[row[i]] = true
			paths = append(paths, row[i])
		}
	}
	view.Candidates = len(paths)
	view.Paths = paths[:min(view.Limit, len(paths))]
	return view, paths
}
