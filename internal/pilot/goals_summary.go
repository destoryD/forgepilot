package pilot

import "slices"

const fullGoalLimit = 20

// Collapsed rows carry only the fields needed to search and count goals.
// Do not embed Goal or GoalStep: both contain the original instructions.
type goalSummaryStep struct {
	Title     string `json:"title"`
	Milestone string `json:"milestone,omitempty"`
}

type goalSummaryRow struct {
	ID        string            `json:"id"`
	Repo      string            `json:"repo"`
	Title     string            `json:"title"`
	Completed int               `json:"completed"`
	Blocked   int               `json:"blocked"`
	Summary   bool              `json:"summary"`
	Steps     []goalSummaryStep `json:"steps"`
}

type goalSummaryBoard struct {
	GoalBoard
	Goals    []any `json:"goals"` // one expanded goal, the rest point into rows
	expanded GoalProgress
	rows     []goalSummaryRow
}

// Count only visible plans. A missing focus and one outside the reader's
// grant have the same fallback, even when the newest plan is private.
func (e *Engine) goalSummaryLocked(actor AccessEntry, focus string) *goalSummaryBoard {
	if len(e.db.Goals) <= fullGoalLimit {
		return nil
	}
	selected, count, nsteps := -1, 0, 0
	for i, g := range e.db.Goals {
		if !actor.AllowsRepo(g.Repo) {
			continue
		}
		if selected < 0 || g.ID == focus {
			selected = i
		}
		count++
		nsteps += len(g.Steps)
	}
	if count <= fullGoalLimit {
		return nil
	}
	b := &goalSummaryBoard{GoalBoard: e.goalHeaderLocked(actor), Goals: make([]any, 0, count), rows: make([]goalSummaryRow, count-1)}
	steps := make([]goalSummaryStep, nsteps-len(e.db.Goals[selected].Steps))
	next := 0
	for i, g := range e.db.Goals {
		if !actor.AllowsRepo(g.Repo) {
			continue
		}
		if i == selected {
			b.expanded = e.goalProgressLocked(g, e.goalQueueScopeLocked(actor))
			b.Goals = append(b.Goals, &b.expanded)
			continue
		}
		row := &b.rows[next]
		next++
		n := len(g.Steps)
		*row = goalSummaryRow{ID: g.ID, Repo: g.Repo, Title: g.Title, Summary: true, Steps: steps[:n:n]}
		steps = steps[n:]
		tasks := e.goalSteps[g.ID]
		row.Completed, row.Blocked, _ = e.goalCounts(g, tasks, nil)
		if slices.ContainsFunc(tasks, e.outsideTaskScope) {
			row.Title = hiddenGoalTitle
			for j := range row.Steps {
				row.Steps[j].Title = hiddenTaskTitle
			}
		} else {
			for j, s := range g.Steps {
				row.Steps[j] = goalSummaryStep{Title: s.Title, Milestone: s.Milestone}
			}
		}
		b.Goals = append(b.Goals, row)
	}
	return b
}

func (b *goalSummaryBoard) redactText(e *Engine) {
	cache := publicTextCache{}
	b.expanded.redactText(e, cache)
	for i := range b.rows {
		row := &b.rows[i]
		row.Title = cache.goalText(e, row.Title)
		for j := range row.Steps {
			s := &row.Steps[j]
			s.Title, s.Milestone = cache.goalText(e, s.Title), cache.goalText(e, s.Milestone)
		}
	}
}
