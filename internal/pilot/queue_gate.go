package pilot

import "time"

// These checks run under Engine.mu. GitHub is checked separately: allowance
// also reports its deadline while the scheduler is paused.
func (e *Engine) schedulerGate() string {
	switch {
	case e.fault != nil:
		return "storage"
	case e.runnerDown:
		return "runner"
	case e.db.Paused:
		return "paused"
	case e.runningCount() >= e.cfg.Workers:
		return "workers"
	}
	return ""
}

func (e *Engine) taskGate(t *Task, busy busyFiles, checked goalVisibility, at time.Time) string {
	switch {
	case t.Paused:
		return "task_paused"
	case e.unbound(t):
		return "identity"
	case e.disabled(t.Repo):
		return "repo_disabled"
	case e.active[t.ID] != nil:
		return "finishing"
	case t.Next.After(at):
		return "backoff"
	case !e.dependenciesMet(t):
		return "dependencies"
	case busy.conflicts(t):
		return "files"
	case e.hiddenGoal(t.GoalID, checked):
		return "goal"
	}
	return ""
}

func (e *Engine) spendGate(loads map[string]repoLoad, t *Task, amount float64) string {
	if load, ok := loads[t.Repo]; ok && load.Running >= load.Workers {
		return "repo_workers"
	}
	return e.dailyBudgetGate(loads, t.Repo, amount)
}

// A workflow quote checks the same funds even when all workers are busy.
func (e *Engine) dailyBudgetGate(loads map[string]repoLoad, repo string, amount float64) string {
	if load, ok := loads[repo]; ok && !load.canReserve(amount) {
		return "repo_budget"
	}
	if amount > 0 && !canReserveDaily(e.db.Spent+e.reserved, amount, e.cfg.Budget) {
		return "budget"
	}
	return ""
}

// Only the task detail includes this snapshot. A role budget estimate may
// remain useful even while an earlier gate (such as pause) prevents dispatch.
type queueDiagnosis struct {
	Gate          string `json:"queue_gate,omitempty"`
	GitHubRetryAt string `json:"github_retry_at,omitempty"`
	BudgetSlot    string `json:"role_budget_slot,omitempty"`
}

type queueProjection struct {
	queueDiagnosis
	Plan *dispatchPlan `json:"dispatch_plan,omitempty"`
}

func (q *queueDiagnosis) first(gate string) {
	if q.Gate == "" {
		q.Gate = gate
	}
}

// Check one waiting task without mutating the dispatch caches, consuming
// review authorization, claiming a worker or reserving role budgets.
func (e *Engine) queueDetails(actor AccessEntry, t *Task, review *TaskEstimate) queueProjection {
	var q queueProjection
	if !e.showPlanning(actor) || t.Status != "queued" {
		return q
	}
	q.Gate = e.schedulerGate()
	if q.Gate == "paused" && e.db.needsReview() {
		q.Gate = "restore"
	}
	at := now()
	if q.Gate == "" {
		if cooldown := e.githubLimit(); cooldown != nil {
			q.Gate = "github"
			q.GitHubRetryAt = knownGitHubDeadline(cooldown, at)
		}
	}
	var loads map[string]repoLoad
	if q.Gate == "" {
		busy := busyFiles{}
		loads = e.repoLoadWithFiles(busy)
		q.Gate = e.taskGate(t, busy, nil, at)
	}
	// Do not quote a hidden route or promise dispatch after repo removal.
	if e.disabled(t.Repo) || e.hideTaskContent(t, nil) {
		return q
	}
	if e.newPRLimitReached(t) {
		q.first("pr_limit")
	}
	_, replay := e.db.Pending[t.ID]
	var choice TaskEstimate
	switch {
	case t.ReviewSource != 0:
		// Only a currently authorized draft has a route selection.
		if replay || review == nil {
			q.first("review")
			return q
		}
		choice = *review
	case replay:
		if q.Gate != "" {
			return q
		}
	default:
		choice = e.cfg.routeEstimates().forTask(t, false)
	}
	if choice.Blocked {
		q.first("route")
		return q
	}
	if q.Gate == "" {
		q.Gate = e.spendGate(loads, t, choice.AttemptUSD)
	}
	cfg, err := e.cfg.withModelRoute(choice.Route).withRepoPolicy(e.cfg.effectivePolicy(t.Repo))
	if err != nil {
		q.first("policy")
		return q
	}
	if choice.AttemptUSD > 0 {
		if e.allowance.claims[t.ID] != nil {
			q.first("finishing")
			return q
		}
		claim, slot := e.roleReservation(t, cfg)
		if slot != "" {
			q.BudgetSlot = slot
			q.first("role_budget")
		} else if claim == nil {
			q.first("policy")
			return q
		}
	}
	if !replay && !t.Archived && t.JournalDigest == "" && e.fault == nil && !e.db.needsReview() && e.active[t.ID] == nil {
		if _, current := e.currentActorLocked(actor); current {
			q.Plan = e.dispatchPlan(cfg, t, choice)
		}
	}
	q.first("ready")
	return q
}
