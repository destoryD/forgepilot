package pilot

import (
	"errors"
	"fmt"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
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
	GitHubRetryAt    string          `json:"github_retry_at,omitempty"`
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

func knownGitHubDeadline(cooldown error, at time.Time) string {
	var limit *forge.RateLimitError
	if errors.As(cooldown, &limit) && limit != nil {
		until := limit.RetryAt.UTC()
		if until.After(at) && until.Year() <= 9999 {
			return until.Format(time.RFC3339Nano)
		}
	}
	return ""
}

// This read-only projection shares maps with e and must stay under e.mu.
func (e *Engine) allowanceViewLocked(day string) *Engine {
	// Project day() without resetting tasks, invalidating views or persisting
	// anything. Active holds and seats cross midnight until work settles.
	// roleReservation reads active holds without changing them.
	view := &Engine{
		cfg: e.cfg, db: e.db, active: e.active, planCancel: e.planCancel,
		allowance: allowanceState{claims: e.allowance.claims, seats: e.allowance.seats},
	}
	if view.db.Day != day {
		view.db.Spent, view.db.PRs = 0, 0
		view.db.RoleSpend, view.db.RepoSpend = nil, nil
	}
	return view
}

func (e *Engine) AllowanceStatus() AllowanceStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	at := now()
	out := AllowanceStatus{
		Mode: e.cfg.Mode, Day: e.accountingDay(at), Workers: e.cfg.Workers,
		Running: e.runningCount(), Roles: []RoleAllowance{},
	}
	if out.Mode == "demo" {
		out.QueueStatus = "demo"
		return out
	}
	view := e.allowanceViewLocked(out.Day)
	out.Daily, out.Spent, out.Reserved = e.cfg.Budget, view.db.Spent, e.reserved
	out.Available = max(0, out.Daily-(out.Spent+out.Reserved))
	out.Unattributed = view.unattributedSpend()
	out.ModelConcurrency, out.ActiveCalls = e.cfg.ModelConcurrency, len(e.allowance.seats)
	out.Roles = view.allowanceRoles()

	// Read the local cooldown once, even when a higher-priority gate applies.
	// The scheduler's fallback delay for an undated error is not a known
	// deadline. Never expose an adapter's error text or guess a retry time.
	cooldown := e.githubLimit()
	out.GitHubRetryAt = knownGitHubDeadline(cooldown, at)

	// Keep the same priority as the global checks at the start of claim.
	switch gate := e.schedulerGate(); {
	case gate != "":
		out.QueueStatus = gate
	case cooldown != nil:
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
	busy := busyFiles{}
	view.repoLoad = view.repoLoadWithFiles(busy)
	estimates := e.cfg.routeEstimates()
	checked := goalVisibility{}
	var revision string
	blocks := map[roleDispatch]string{}
	for i := len(e.db.Tasks) - 1; i >= 0; i-- {
		t := e.db.Tasks[i]
		if t.Status != "queued" || e.taskGate(t, busy, checked, at) != "" {
			continue
		}
		reservedPR := e.db.Day == out.Day && t.ReservedPR
		if t.Number == 0 && !reservedPR && view.db.PRs >= e.cfg.PRs {
			continue
		}
		_, replay := e.db.Pending[t.ID]
		choice := estimates.forTask(t, replay)
		if t.ReviewSource != 0 {
			if revision == "" {
				revision = e.revision()
			}
			draft := e.db.ReviewCandidates[t.ID]
			if replay || !e.reviewReady(t, draft) || draft.AuthorizedRevision != estimates.reviewRevision(revision, t.Feedback != "", choice) {
				continue
			}
			if reason, _ := e.cfg.reviewBlock(t, draft, choice); reason != "" {
				continue
			}
		}
		amount := choice.AttemptUSD
		if choice.Blocked || amount <= 0 || !view.canDispatchRepo(t, amount) ||
			!canReserveDaily(out.Spent+out.Reserved, amount, out.Daily) || e.allowance.claims[t.ID] != nil {
			continue
		}
		key := t.roleDispatch(choice.Route)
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
