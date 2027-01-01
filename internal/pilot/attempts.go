package pilot

import (
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	attemptsPerTask  = 8
	attemptsTotal    = 1024
	attemptDiffLimit = 8 << 10
	attemptFileLimit = 4 << 10
	attemptTextLimit = 512
)

// AttemptRecord is an observation of one dispatch, never an instruction to
// resume it. The publication journal remains the sole authority for replay.
type AttemptRecord struct {
	SettingsAtClaim attemptSettings `json:"settings_at_claim,omitzero"`
	ReviewSource    sourceAttempt   `json:"review_source_attempt,omitempty"`
	PRRechecked     bool            `json:"pr_rechecked,omitempty"`
	Estimated       bool            `json:"estimated,omitempty"`
	Attempt         int             `json:"attempt"`
	Started         time.Time       `json:"started_at"`
	Finished        time.Time       `json:"finished_at,omitzero"`
	Status          string          `json:"status"`
	Replay          bool            `json:"replay,omitempty"`
	Simulated       bool            `json:"simulated,omitempty"`
	Decision        string          `json:"decision,omitempty"`
	Cost            float64         `json:"cost_usd"`
	Calls           int             `json:"calls"`
	Files           []string        `json:"files,omitempty"`
	Summary         string          `json:"summary,omitempty"`
	Diff            string          `json:"diff,omitempty"`
	Truncated       bool            `json:"truncated,omitempty"`
	Hidden          bool            `json:"hidden,omitempty"`
	Review          string          `json:"review,omitempty"`
	Failure         string          `json:"failure,omitempty"`
	PR              int             `json:"pr_number,omitempty"`
}

// Called under the engine lock alongside each existing persistent transition.
// Do not add writes or confuse a previous patch with a failed new proposal.
func (e *Engine) beginAttempt(t *Task) {
	if e.db.History == nil {
		e.db.History = map[string][]AttemptRecord{}
	}
	_, replay := e.db.Pending[t.ID]
	a := AttemptRecord{Attempt: t.Attempt, Started: t.Updated, Status: "running", Replay: replay, Simulated: e.cfg.Mode == "demo"}
	if e.cfg.Mode == "live" && !replay {
		// This is the version used to resolve the winning route and repo
		// policy. Their derived worker config has no settings history ID.
		a.SettingsAtClaim = attemptSettings{Version: e.db.Settings.Version, Revision: e.revision()}
	}
	history := e.db.History[t.ID]
	if len(history) >= attemptsPerTask {
		history = slices.Delete(history, 0, 1)
	}
	e.db.History[t.ID] = append(history, a)
	var oldest string
	count := 0
	for id, items := range e.db.History {
		count += len(items)
		if items[0].Finished.IsZero() {
			continue
		}
		if oldest == "" || items[0].Started.Before(e.db.History[oldest][0].Started) {
			oldest = id
		}
	}
	if count > attemptsTotal && oldest != "" {
		items := slices.Delete(e.db.History[oldest], 0, 1)
		if len(items) == 0 {
			delete(e.db.History, oldest)
		} else {
			e.db.History[oldest] = items
		}
	}
}

func (e *Engine) openAttempt(id string) *AttemptRecord {
	records := e.db.History[id]
	if len(records) == 0 || !records[len(records)-1].Finished.IsZero() {
		return nil
	}
	return &records[len(records)-1]
}

func (e *Engine) recordAttemptCall(t *Task, rec CallRecord) {
	if a := e.openAttempt(t.ID); a != nil && a.Attempt == rec.Attempt {
		a.Estimated = a.Estimated || rec.Estimated
		a.Cost += rec.Cost
		a.Calls++
	}
}

// Suppress a suspect patch as a whole. Partial substitution could disclose
// other lines of a credential or present an inaccurate diff to an operator.
var attemptSensitive = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|(?:gh[opsur]_|github_pat_|sk-|fp1_|xox[baprs]-|AIza)[A-Za-z0-9_-]{12,}|(?:AKIA|ASIA)[A-Z0-9]{16}|(?:bearer\s+|(?:token|password|api[_-]?key|secret)["']?\s*[:=]\s*)\S+|https?://[^\s/]+@|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)

func attemptText(s string) string {
	if attemptSensitive.MatchString(s) {
		return ""
	}
	return strings.Clone(clip(strings.Join(strings.Fields(s), " "), attemptTextLimit-len("…")))
}

func (e *Engine) stageAttempt(t *Task, status string, patch bool) {
	a := e.openAttempt(t.ID)
	if a == nil {
		return
	}
	a.Status = status
	if !patch && !(a.Replay && status == "publishing") {
		return
	}
	if len(t.Files) == 0 || len(t.Files) > 50 {
		a.Hidden = true
		return
	}
	files := 0
	for _, path := range t.Files {
		files += len(path)
		if files > attemptFileLimit || !safeName(path) || attemptSensitive.MatchString(path) {
			a.Hidden = true
			return
		}
	}
	a.Files = slices.Clone(t.Files)
	if attemptSensitive.MatchString(t.Diff) {
		a.Hidden = true
		return
	}
	a.Summary = attemptText(t.Summary)
	if a.Replay {
		return
	}
	if len(t.Diff) > attemptDiffLimit {
		a.Truncated = true
		a.Diff = strings.Clone(clip(t.Diff, attemptDiffLimit-len("…")))
	} else {
		a.Diff = t.Diff
	}
}

func (e *Engine) reviewedAttempt(id, verdict string) {
	if a := e.openAttempt(id); a != nil && !a.Hidden {
		a.Review = attemptText(verdict)
		if a.Review == "" {
			a.Review = "独立审查通过"
		}
	}
}

func (e *Engine) finishAttempt(t *Task, err error, interrupted bool) {
	a := e.openAttempt(t.ID)
	if a == nil {
		return
	}
	a.Finished = now()
	if a.Finished.Before(a.Started) {
		a.Finished = a.Started
	}
	switch {
	case t.Status == "cancelled":
		a.Status = "cancelled"
	case interrupted:
		a.Status = "interrupted"
	case t.Status == "pr_open" || t.Status == "closed" || t.Status == "merged":
		a.Status = t.Status
		a.PR = t.Number
	case t.Status == "awaiting_approval":
		a.Status = t.Status
	default:
		a.Status = "failed"
		if t.Status == "queued" {
			a.Status = "retry"
		}
		// No arbitrary error text, test output, remote diagnostics or prompts.
		a.Failure = "执行失败"
		var repeated *repeatedFailure
		if errors.As(err, &repeated) {
			a.Failure = repeated.reason
		} else if len(rejectingRoles(err)) > 0 {
			// Review feedback can itself mention failing tests and timeouts.
			// Use the recorded decision before inspecting free-form text.
			a.Failure = "审查未通过"
		} else if errors.Is(err, errModelSeatTimeout) {
			a.Failure = "模型名额等待超时"
		} else if t.ReviewStop == reviewService {
			a.Failure = failureGroup(t)
		} else if errors.Is(err, context.DeadlineExceeded) {
			a.Failure = "执行超时"
		} else if err != nil {
			a.Failure = failureGroup(&Task{Status: "failed", Error: err.Error()})
		}
	}
}

// Startup closes an interrupted claim without manufacturing attempts for
// older state files. Cancellation may have been saved just before exit.
func (e *Engine) recoverAttempts() {
	for _, t := range e.db.Tasks {
		if e.openAttempt(t.ID) != nil {
			e.finishAttempt(t, nil, true)
		}
	}
}

func (e *Engine) markAttemptDecision(id, decision string) *AttemptRecord {
	records := e.db.History[id]
	if len(records) == 0 {
		return nil
	}
	a := &records[len(records)-1]
	if a.Status != "awaiting_approval" || a.Decision != "" {
		return nil
	}
	a.Decision = decision
	return a
}

// AttemptHistory returns independent copies. A deployment may have removed
// the repository or narrowed its path allowlist since the worker ran.
func (e *Engine) AttemptHistory(id string) ([]AttemptRecord, bool) {
	rows, ok := e.AttemptViews(id)
	if !ok {
		return nil, false
	}
	out := make([]AttemptRecord, len(rows))
	for i := range rows {
		out[i] = rows[i].AttemptRecord
	}
	return out, true
}

// AttemptView belongs only to the history response. Never persist another
// copy of model usage, or expose a pending call as a settled one.
type AttemptView struct {
	AttemptRecord
	SettingsSnapshot   *AttemptSettingsSnapshot   `json:"settings_snapshot,omitempty"`
	SettingsComparison *AttemptSettingsComparison `json:"settings_comparison,omitempty"`
	AgentCalls         []CallRecord               `json:"agent_calls,omitempty"`
	CallsIncomplete    bool                       `json:"calls_incomplete,omitempty"`
}

// appendCall records each charge and increments the open attempt together.
// Both histories drop prefixes independently. Align from the tail by count,
// not by attempt number (an unpaid, interrupted dispatch may reuse it).
// Do not sort by time: startup settlement records the original start instant.
// If a boundary cannot be verified, omit details for this and older rows.
func (a AttemptRecord) takeCalls(remaining []CallRecord) (batch, older []CallRecord) {
	if a.Calls < 0 || a.Calls > len(remaining) {
		return nil, nil
	}
	start := len(remaining) - a.Calls
	batch = remaining[start:]
	var cost float64
	for _, c := range batch {
		if c.Attempt != a.Attempt || c.Time.IsZero() || c.Time.Before(a.Started) ||
			!a.Finished.IsZero() && c.Time.After(a.Finished) || c.Duration < 0 || !validCost(c.Cost) ||
			c.Stage != "plan" && c.Stage != "code" && c.Stage != "review" ||
			c.Status != "ok" && c.Status != "failed" && c.Status != "simulated" ||
			(c.Status == "simulated") != a.Simulated {
			return nil, nil
		}
		cost += c.Cost
	}
	if !validCost(cost) || math.Abs(cost-a.Cost) > 1e-12*max(cost, a.Cost) {
		return nil, nil
	}
	return batch, remaining[:start]
}

// AttemptViews preserves the original in-process history without any
// privileged settings metadata.
func (e *Engine) AttemptViews(id string) ([]AttemptView, bool) {
	return e.AttemptViewsFor(id, AccessEntry{Scope: "all"})
}

// AttemptViewsFor applies the same scope and redaction to each card and its
// settled calls under a single lock, even while parallel roles are returning.
func (e *Engine) AttemptViewsFor(id string, actor AccessEntry) ([]AttemptView, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.find(id)
	if t == nil || !actor.AllowsRepo(t.Repo) {
		return nil, false
	}
	repo, ok := e.cfg.repo(t.Repo)
	if !ok || repo.Base != t.Base || e.disabled(t.Repo) {
		return nil, false
	}
	out := []AttemptView{}
	if e.hideTaskContent(t, nil) {
		return out, true
	}
	var versions *attemptSettingsCache
	if e.showPlanning(actor) && actor.validScope() {
		if _, current := e.currentActorLocked(actor); current {
			versions = &attemptSettingsCache{seen: make(map[attemptSettings][]string)}
		}
	}
	remaining := t.Calls
	cache := publicTextCache{}
	for _, a := range slices.Backward(e.db.History[id]) {
		// Consume private rows too, before path filtering, so their calls
		// cannot slide into an older visible attempt with the same number.
		batch, older := a.takeCalls(remaining)
		remaining = older
		if slices.ContainsFunc(a.Files, func(path string) bool { return !allowed(repo, path) }) {
			continue
		}
		a.Files = slices.Clone(a.Files)
		if a.Hidden || attemptSensitive.MatchString(a.Diff) || slices.ContainsFunc(a.Files, attemptSensitive.MatchString) ||
			e.containsModelCredential(a.Diff) || slices.ContainsFunc(a.Files, e.containsModelCredential) {
			a.Hidden = true
			a.Diff, a.Summary, a.Review, a.Files = "", "", "", nil
		}
		a.Summary = cache.text(e.redactCredential(a.Summary))
		a.Review = cache.text(e.redactCredential(a.Review))
		a.Failure = cache.text(e.redactCredential(a.Failure))
		// AttemptRecord is embedded in both the legacy and the public view.
		// Strip the private reference even for the deployment administrator.
		ref := a.SettingsAtClaim
		a.SettingsAtClaim = attemptSettings{}
		row := AttemptView{AttemptRecord: a}
		if versions != nil && !a.Hidden && !a.Simulated && !a.Replay && ref.Revision != "" {
			row.SettingsSnapshot, row.SettingsComparison = versions.describe(e, ref)
		}
		if a.Calls > 0 {
			if a.Hidden || len(batch) != a.Calls {
				row.CallsIncomplete = true
			} else {
				row.AgentCalls = make([]CallRecord, len(batch))
				for i, call := range batch {
					row.AgentCalls[i] = cache.call(e, call)
				}
			}
		}
		out = append(out, row)
	}
	return out, true
}

func (e *Engine) validateAttempts() error {
	if len(e.db.History) == 0 {
		return nil
	}
	bad := errors.New("invalid task attempt history")
	total := 0
	tasks := make(map[string]*Task, len(e.db.Tasks))
	for _, t := range e.db.Tasks {
		if t != nil {
			tasks[t.ID] = t
		}
	}
	for id, records := range e.db.History {
		t := tasks[id]
		total += len(records)
		if t == nil || len(records) == 0 || len(records) > attemptsPerTask || total > attemptsTotal {
			return bad
		}
		for i, a := range records {
			if ref := a.SettingsAtClaim; ref != (attemptSettings{}) &&
				(e.db.Schema < 10 || e.db.Mode != "live" || a.Simulated || a.Replay || e.db.Settings == nil ||
					ref.Version > e.db.Settings.Version || !accessDigest.MatchString(ref.Revision)) {
				return errAttemptSettings
			}
			if a.ReviewSource != 0 && (e.db.Schema < 9 || e.db.Mode != "live" || a.Replay || a.Simulated || a.Attempt <= 1 || int(a.ReviewSource) != a.Attempt-1) {
				return bad
			}
			if a.Attempt < 1 || a.Started.IsZero() || a.Calls < 0 || a.PR < 0 ||
				a.Cost < 0 || math.IsNaN(a.Cost) || math.IsInf(a.Cost, 0) {
				return bad
			}
			if len(a.Files) > 50 || len(a.Summary) > attemptTextLimit || len(a.Review) > attemptTextLimit ||
				len(a.Failure) > 128 || len(a.Diff) > attemptDiffLimit || !utf8.ValidString(a.Diff) {
				return bad
			}
			switch a.Status {
			case "running", "testing", "reviewing", "publishing":
				if i != len(records)-1 || !a.Finished.IsZero() || a.Attempt != t.Attempt || (t.Status != a.Status && t.Status != "cancelled") {
					return bad
				}
			case "merged", "closed":
				if e.db.Schema < 6 || a.PR <= 0 || a.PR != t.Number || a.Status != t.Status || a.Finished.Before(a.Started) {
					return bad
				}
			case "retry", "failed", "interrupted", "cancelled", "pr_open", "awaiting_approval":
				if a.Finished.Before(a.Started) {
					return bad
				}
			default:
				return bad
			}
			if a.PRRechecked && (e.db.Schema < 6 || e.db.Mode != "live" || a.Replay || a.Simulated || a.PR <= 0 || a.PR != t.Number || a.Cost != 0 ||
				a.Calls != 0 || a.Diff != "" || a.Status != "pr_open" && a.Status != "merged" && a.Status != "closed") {
				return bad
			}
			if a.Decision != "" && (a.Status != "awaiting_approval" || (a.Decision != "approve" && a.Decision != "reject")) {
				return bad
			}
			if (a.Replay && (a.Calls != 0 || a.Cost != 0 || a.Diff != "")) || (a.PR > 0 && a.Status != "pr_open" && a.Status != "merged" && a.Status != "closed") {
				return bad
			}
			if len(a.Files) == 0 && (a.Diff != "" || a.Summary != "" || a.Review != "") {
				return bad
			}
			size := 0
			for _, path := range a.Files {
				size += len(path)
				if size > attemptFileLimit || !safeName(path) {
					return bad
				}
			}
		}
	}
	return nil
}
