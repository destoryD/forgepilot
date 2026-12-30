package pilot

import "time"

// A registration can outlive the request while parallel siblings drain.
// It is neither a settled charge nor evidence of a live connection.
type pendingCall struct {
	Attempt  int       `json:"attempt"`
	Stage    string    `json:"stage"`
	Name     string    `json:"name"`
	Provider string    `json:"provider"`
	Model    string    `json:"model"`
	Fallback bool      `json:"fallback"`
	Started  time.Time `json:"started_at"`
	Estimate float64   `json:"estimate_usd"`
}

// TaskDetail holds e.mu, so each call is either pending or settled in this
// response. Use the registered route, never the current editable profiles.
func (e *Engine) pendingCallsLocked(actor AccessEntry, t *Task) []pendingCall {
	if !e.showPlanning(actor) || len(e.db.Inflight) == 0 || t.Status != "running" && t.Status != "reviewing" ||
		e.active[t.ID] == nil || e.fault != nil || e.db.needsReview() || e.disabled(t.Repo) || e.hideTaskContent(t, nil) {
		return nil
	}
	if _, current := e.currentActorLocked(actor); !current {
		return nil
	}
	a := e.openAttempt(t.ID)
	if _, publishing := e.db.Pending[t.ID]; publishing || a == nil || a.Hidden || a.Started.IsZero() ||
		a.Attempt < 1 || attemptSensitive.MatchString(a.Diff) || e.containsModelCredential(a.Diff) {
		return nil
	}
	repo, ok := e.cfg.repo(t.Repo)
	if !ok || repo.Base != t.Base {
		return nil
	}
	for _, path := range a.Files {
		if !allowed(repo, path) || attemptSensitive.MatchString(path) || e.containsModelCredential(path) {
			return nil
		}
	}
	// Check the same history boundary as AttemptViews. A repeated attempt
	// number alone cannot distinguish two dispatches.
	settled, older := a.takeCalls(t.Calls)
	if len(settled) != a.Calls || a.Calls == 0 && a.Cost != 0 ||
		len(older) > 0 && !older[len(older)-1].Time.Before(a.Started) {
		return nil
	}
	var rows []pendingCall
	for i, c := range e.db.Inflight {
		if c.TaskID != t.ID {
			continue
		}
		hold := e.allowance.claims[t.ID][c.Name]
		if hold == nil || hold.slot != c.Slot || !c.belongsTo(t, a) || c.conflicts(e.db.Inflight[:i]) ||
			c.Started.After(t.Updated) || a.ReviewSource != 0 && c.Stage != "review" {
			return nil
		}
		for _, label := range []string{c.Name, c.Provider, c.Model} {
			if !e.safeDispatchLabel(repo, label) {
				return nil
			}
		}
		rows = append(rows, pendingCall{
			Attempt: c.Attempt, Stage: c.Stage, Name: c.Name, Provider: c.Provider, Model: c.Model,
			Fallback: c.Fallback, Started: c.Started, Estimate: c.Estimate,
		})
	}
	return rows
}
