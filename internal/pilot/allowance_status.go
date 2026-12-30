package pilot

import (
	"fmt"
	"time"

	"forgepilot/internal/agent"
)

// AllowanceStatus is an administrator-only UTC snapshot. A zero limit is
// uncapped. In that case Available is zero, as there is no finite balance.
// QueueStatus is "checked" only when claim can reach individual tasks.
// Other values name the first global gate, or "demo" for simulated work.
// Blocked counts each eligible task once at its first failing daily role.
type AllowanceStatus struct {
	Mode             string          `json:"mode"`
	Day              string          `json:"day"`
	Daily            float64         `json:"daily_usd"`
	Spent            float64         `json:"spent_usd"`
	Reserved         float64         `json:"reserved_usd"`
	Available        float64         `json:"available_usd"`
	Unattributed     float64         `json:"unattributed_usd"`
	Workers          int             `json:"workers"`
	Running          int             `json:"running"`
	ModelConcurrency int             `json:"model_concurrency"`
	ActiveCalls      int             `json:"active_calls"`
	QueueStatus      string          `json:"queue_status"`
	Blocked          int             `json:"blocked"`
	Roles            []RoleAllowance `json:"roles"`
}

// Only stable slots are public. EffectiveConcurrency includes tighter limits
// on in-flight seats from a prior configuration. The independent per-model
// and worker gates still apply. Available also deducts unattributed spend
// from old volumes, exactly as dailyCommitted does for a new reservation.
type RoleAllowance struct {
	Slot                 string  `json:"slot"`
	Configured           bool    `json:"configured"`
	Enabled              bool    `json:"enabled"`
	Daily                float64 `json:"daily_usd"`
	Attempt              float64 `json:"attempt_usd"`
	Spent                float64 `json:"spent_usd"`
	Reserved             float64 `json:"reserved_usd"`
	Available            float64 `json:"available_usd"`
	MaxConcurrency       int     `json:"max_concurrency"`
	EffectiveConcurrency int     `json:"effective_concurrency"`
	ActiveCalls          int     `json:"active_calls"`
	Blocked              int     `json:"blocked"`
}

func (e *Engine) AllowanceStatus() AllowanceStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	at := now()
	out := AllowanceStatus{
		Mode: e.cfg.Mode, Day: at.Format(time.DateOnly), Workers: e.cfg.Workers,
		Running: e.runningCount(), Roles: []RoleAllowance{},
	}
	if out.Mode == "demo" {
		out.QueueStatus = "demo"
		return out
	}
	// Project day() without resetting tasks, invalidating views or persisting
	// anything. Active holds and seats cross midnight until work settles.
	// roleReservation reads active holds without changing them.
	view := &Engine{
		cfg: e.cfg, db: e.db, active: e.active, planCancel: e.planCancel,
		allowance: allowanceState{claims: e.allowance.claims, seats: e.allowance.seats},
	}
	if view.db.Day != out.Day {
		view.db.Spent, view.db.PRs = 0, 0
		view.db.RoleSpend, view.db.RepoSpend = nil, nil
	}
	out.Daily, out.Spent, out.Reserved = e.cfg.Budget, view.db.Spent, e.reserved
	out.Available = max(0, out.Daily-(out.Spent+out.Reserved))
	out.Unattributed = view.unattributedSpend()
	out.ModelConcurrency, out.ActiveCalls = e.cfg.ModelConcurrency, len(e.allowance.seats)
	out.Roles = view.allowanceRoles()

	// Keep the same priority as the global checks at the start of claim.
	switch {
	case e.fault != nil:
		out.QueueStatus = "storage"
	case e.runnerDown:
		out.QueueStatus = "runner"
	case e.db.Paused:
		out.QueueStatus = "paused"
	case out.Running >= out.Workers:
		out.QueueStatus = "workers"
	case e.githubLimit() != nil: // local cooldown, never a GitHub request
		out.QueueStatus = "github"
	default:
		out.QueueStatus = "checked"
		for _, row := range out.Roles {
			if row.Enabled && row.Daily > 0 {
				e.countAllowanceBlocks(view, at, &out)
				break
			}
		}
	}
	return out
}

func (view *Engine) allowanceRoles() []RoleAllowance {
	team := view.cfg.team()
	rows := make([]RoleAllowance, 0, 10)
	add := func(slot string, p agent.Profile, configured, enabled bool) {
		spent, retained := view.db.RoleSpend[slot]
		row := RoleAllowance{
			Slot: slot, Configured: configured, Enabled: enabled, Spent: spent,
			Daily: p.DailyUSD, Attempt: p.AttemptUSD, MaxConcurrency: p.Concurrency,
			EffectiveConcurrency: p.Concurrency,
		}
		reserved, held := view.roleReserved(slot)
		row.Reserved = reserved
		for seat := range view.allowance.seats {
			if seat.slot == slot {
				row.ActiveCalls++
				row.EffectiveConcurrency = tighterCap(row.EffectiveConcurrency, seat.roleLimit)
			}
		}
		if configured || retained || held || row.ActiveCalls > 0 {
			row.Available = max(0, row.Daily-(row.Spent+view.unattributedSpend()+reserved))
			rows = append(rows, row)
		}
	}
	add("main", team.Main, true, true)
	add("planner", team.Planner.Profile, true, team.Planner.Enabled)
	add("repair", team.Repair.Profile, true, team.Repair.Enabled)
	add("reviewer", team.Reviewer, true, true)
	for i := range 6 {
		var s Specialist
		if i < len(team.Specialists) {
			s = team.Specialists[i]
		}
		add(fmt.Sprintf("specialist:%d", i+1), s.Profile, i < len(team.Specialists), s.Enabled)
	}
	return rows
}

// Evaluate each waiting task against the same current snapshot. Do not
// simulate future work, invalidate a stale review or advance a task attempt.
func (e *Engine) countAllowanceBlocks(view *Engine, at time.Time, out *AllowanceStatus) {
	view.repoLoad = view.currentRepoLoad()
	// busy looks up active jobs by ID. Bound each lookup to the worker set
	// instead of rescanning a large history for every queued task.
	view.db.Tasks = make([]*Task, 0, len(e.active))
	for _, t := range e.db.Tasks {
		if _, active := e.active[t.ID]; active {
			view.db.Tasks = append(view.db.Tasks, t)
		}
	}
	estimates := e.cfg.routeEstimates()
	checked := goalVisibility{}
	var revision string
	type dispatch struct {
		repo           string
		route          int
		repair, review bool
	}
	// After the task-specific gates, costs depend only on the chosen
	// route, repository policy, repair path and review-only selection.
	blocks := map[dispatch]string{}
	for i := len(e.db.Tasks) - 1; i >= 0; i-- {
		t := e.db.Tasks[i]
		if t.Status != "queued" || t.Paused || e.unbound(t) || e.disabled(t.Repo) || e.active[t.ID] != nil ||
			t.Next.After(at) || !e.dependenciesMet(t) || view.busy(t, t.Files) || e.hiddenGoal(t.GoalID, checked) {
			continue
		}
		reservedPR := e.db.Day == out.Day && t.ReservedPR
		if t.Number == 0 && !reservedPR && view.db.PRs >= e.cfg.PRs {
			continue
		}
		_, replay := e.db.Pending[t.ID]
		if t.ReviewSource != 0 {
			if revision == "" {
				revision = e.revision()
			}
			draft := e.db.ReviewCandidates[t.ID]
			if replay || !e.reviewReady(t, draft) || draft.AuthorizedRevision != revision {
				continue
			}
		}
		choice := estimates.forTask(t, replay)
		amount := choice.AttemptUSD
		if choice.Blocked || amount <= 0 || !view.canDispatchRepo(t, amount) ||
			!canReserveDaily(out.Spent+out.Reserved, amount, out.Daily) || e.allowance.claims[t.ID] != nil {
			continue
		}
		key := dispatch{t.Repo, choice.Route, t.Feedback != "", t.ReviewSource != 0 || t.reviewDraft != nil}
		slot, seen := blocks[key]
		if !seen {
			cfg, err := e.cfg.withModelRoute(choice.Route).withRepoPolicy(e.cfg.effectivePolicy(t.Repo))
			if err == nil {
				_, slot = view.roleReservation(t, cfg)
			}
			blocks[key] = slot
		}
		if slot != "" {
			for i := range out.Roles {
				if out.Roles[i].Slot == slot {
					out.Roles[i].Blocked++
					out.Blocked++
					break
				}
			}
		}
	}
}

// Task details show a cost estimate even if a different gate (for example
// a paused scheduler) has priority. Keep the stable slot private to admins.
func (e *Engine) taskBudgetSlot(actor AccessEntry, t *Task) string {
	if !e.showPlanning(actor) || t.Status != "queued" || e.disabled(t.Repo) ||
		e.allowance.claims[t.ID] != nil || e.hideTaskContent(t, nil) {
		return ""
	}
	if _, ok := e.cfg.repo(t.Repo); !ok {
		return ""
	}
	if _, replay := e.db.Pending[t.ID]; replay {
		return ""
	}
	if t.ReviewSource != 0 {
		draft := e.db.ReviewCandidates[t.ID]
		if !e.reviewReady(t, draft) || draft.AuthorizedRevision != e.revision() {
			return ""
		}
	}
	choice := e.cfg.routeEstimates().forTask(t, false)
	if choice.Blocked || choice.AttemptUSD <= 0 {
		return ""
	}
	cfg, err := e.cfg.withModelRoute(choice.Route).withRepoPolicy(e.cfg.effectivePolicy(t.Repo))
	if err != nil {
		return ""
	}
	_, slot := e.roleReservation(t, cfg)
	return slot
}
