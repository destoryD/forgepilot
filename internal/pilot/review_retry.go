package pilot

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// ReviewRetryQuote contains no proposal bytes. Only the actor who requested
// the current quote can accept it, and only while the task remains failed.
type ReviewRetryQuote struct {
	SourceAttempt  int           `json:"source_attempt"`
	BaseSHA        string        `json:"base_sha"`
	EstimateUSD    float64       `json:"estimate_usd"`
	Revision       string        `json:"revision,omitempty"`
	Queued         bool          `json:"queued"`
	WaitUntil      string        `json:"wait_until,omitempty"`
	BlockedReason  string        `json:"blocked_reason,omitempty"`
	ContextBlocked bool          `json:"context_blocked,omitempty"`
	Plan           *dispatchPlan `json:"plan,omitempty"`
	authorization  string
}

type ReviewRetryInput struct {
	Revision  string `json:"revision"`
	Confirmed bool   `json:"confirmed"`
}

// Old queued grants bind only the configuration. If a corrected review
// now passes a cap that rejected this team in a previous release, bind the
// selection too. Either direction of an upgrade then requires fresh consent
// for the changed route, while ordinary queued grants remain valid.
func (p routeEstimates) reviewRevision(revision string, t *Task, choice TaskEstimate) string {
	if choice.Blocked || choice.MaxAttemptUSD == 0 {
		return revision
	}
	rate := p.rates(t.Repo, t.Source).prices[choice.Route]
	raw := rate.reviewFirst
	if t.Feedback != "" {
		raw = rate.reviewRepair
	}
	if raw > choice.MaxAttemptUSD {
		return digest([]any{"review-route-v2", revision, choice})
	}
	return revision
}

func (e *Engine) reviewReady(t *Task, c reviewCandidate) bool {
	r, ok := e.cfg.repo(t.Repo)
	return ok && r.Base == t.Base && !e.disabled(t.Repo) && !e.hideTaskContent(t, nil) &&
		!e.db.needsReview() && e.dependenciesMet(t) && c.matches(t) && e.reviewDataAllowed(t, c.Changes, r)
}

func (e *Engine) reviewQuoteLocked(actor AccessEntry, t *Task) *ReviewRetryQuote {
	q, _ := e.reviewSelectionLocked(actor, t)
	return q
}

// Share one draft validation and route selection with the queue diagnosis.
// A valid authorization can still hit a route cap. Return the blocked
// estimate internally, never as a quote that could be accepted.
func (e *Engine) reviewSelectionLocked(actor AccessEntry, t *Task) (*ReviewRetryQuote, *TaskEstimate) {
	c, ok := e.db.ReviewCandidates[t.ID]
	if !ok || (actor.Role != "admin" && actor.Role != "operator") || !actor.AllowsRepo(t.Repo) {
		return nil, nil
	}
	if _, current := e.currentActorLocked(actor); !current || !e.reviewReady(t, c) {
		return nil, nil
	}
	queued := t.Status == "queued"
	if queued && t.ReviewSource == 0 || !queued && t.Status != "failed" {
		return nil, nil
	}
	next := *t
	next.ReviewSource = sourceAttempt(c.SourceAttempt)
	estimates := e.cfg.routeEstimates()
	choice := estimates.forTask(&next, false)
	revision := e.revision()
	grant := estimates.reviewRevision(revision, t, choice)
	if queued && c.AuthorizedRevision != grant {
		return nil, nil
	}
	if choice.Blocked || e.fault != nil {
		return nil, &choice
	}
	q := &ReviewRetryQuote{SourceAttempt: c.SourceAttempt, BaseSHA: c.BaseSHA, EstimateUSD: choice.AttemptUSD, Queued: queued}
	q.BlockedReason, q.ContextBlocked = e.cfg.reviewBlock(&next, c, choice)
	if q.BlockedReason != "" {
		// Never sign an estimate that cannot be admitted on any day.
		return q, &choice
	}
	if e.showPlanning(actor) {
		q.WaitUntil = knownGitHubDeadline(e.githubLimit(), now())
	}
	if !queued {
		q.authorization = grant
		q.Revision = digest([]any{e.started, actor.ID, revision, c.Digest, t.ID, t.Updated, choice})
	}
	return q, &choice
}

// Re-read both the current grant and the immutable estimate under the claim
// lock. The audit and the one-shot authorization share the same replacement.
func (e *Engine) RetryReview(actor AccessEntry, id string, input ReviewRetryInput) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.db.needsReview() {
		return ErrRestoreRequired
	}
	if !input.Confirmed {
		return errors.New("请先确认复测、独立审查与预计费用")
	}
	t := e.find(id)
	if t == nil || !actor.AllowsRepo(t.Repo) {
		return ErrNoTask
	}
	q := e.reviewQuoteLocked(actor, t)
	if q != nil && q.BlockedReason != "" {
		return errors.New(q.BlockedReason)
	}
	if !accessDigest.MatchString(input.Revision) {
		return errors.New("请先确认复测、独立审查与预计费用")
	}
	if q == nil || q.Queued || q.Revision != input.Revision {
		return errors.New("重审条件或预估费用已变化，请刷新任务后重新确认")
	}
	if err := e.checkAction(t, "retry", nil); err != nil {
		return err
	}
	if e.retryConflict(map[string]*Task{id: t}) {
		return duplicate
	}
	old, before := *t, e.db.ReviewCandidates[id]
	t.Logs = slices.Clone(t.Logs)
	c := before
	c.AuthorizedRevision = q.authorization
	e.db.ReviewCandidates[id] = c
	t.Max = t.Attempt + 1
	t.ReviewSource = sourceAttempt(t.Attempt)
	t.Error, t.Next, t.Paused = "", time.Time{}, false
	t.move("queued", "已确认重审费用，等待核对基准、复测和独立审查。发布仍需人工批准")
	if err := e.saveAccess(e.accessCopy(), actor, "tasks.review-retry", digest(id)[:24]); err != nil {
		*t = old
		e.db.ReviewCandidates[id] = before
		return err
	}
	return nil
}

// Only unclaimed one-shot grants are revoked, including paused ones. A
// running review has already consumed and removed its saved candidate.
func (e *Engine) queuedReviewGrants() []*Task {
	if len(e.db.ReviewCandidates) == 0 {
		return nil
	}
	var grants []*Task
	for _, t := range e.db.Tasks {
		if t.ReviewSource != 0 {
			grants = append(grants, t)
		}
	}
	slices.SortFunc(grants, func(a, b *Task) int { return strings.Compare(a.ID, b.ID) })
	return grants
}

func (e *Engine) settingsReviewGuard(req SettingsPatch, candidate Config, tasks []*Task) string {
	// A preflight cooldown can return the same patch and source attempt for
	// fresh consent. Bind the task update too, not just the proposal digest.
	type grant struct {
		ID, Digest, Authorization string
		Source                    sourceAttempt
		Updated                   time.Time
	}
	grants := make([]grant, 0, len(tasks))
	for _, t := range tasks {
		c := e.db.ReviewCandidates[t.ID]
		grants = append(grants, grant{t.ID, c.Digest, c.AuthorizedRevision, t.ReviewSource, t.Updated})
	}
	return digest([]any{"settings-review-v1", req.Revision, req.Reset, req.Rollback, candidate.settingsBase(), grants})
}

func (e *Engine) revokeQueuedReviews(tasks []*Task, version uint64) (undo func()) {
	if len(tasks) == 0 {
		return func() {}
	}
	prior := maps.Clone(e.db.ReviewCandidates)
	updated := make(map[*Task]Task, len(tasks))
	message := fmt.Sprintf("设置版本 %d 已生效，已撤销单次重审授权并保留原补丁。请重新确认复测和审查费用", version)
	for _, t := range tasks {
		updated[t] = *t
		t.Logs = slices.Clone(t.Logs)
		e.stopQueuedReview(t, prior[t.ID], message)
	}
	return func() {
		e.db.ReviewCandidates = prior
		for t, old := range updated {
			*t = old
		}
	}
}
