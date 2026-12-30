package pilot

import (
	"errors"
	"time"
)

// Only the pre-test snapshot path returns this exact error. In particular a
// sandbox or reviewer failure must not be mistaken for a GitHub cooldown.
var errReviewSnapshotLimit = errors.New("GitHub 限流，重审在复测前停止。未保留候选，请人工核对")

// A worker removes the candidate when it claims the review. Preserve its
// slot until it either returns the original bytes or proceeds to testing.
// The worker completing a task has already been removed from e.active.
func (e *Engine) reviewSpaceAvailable() bool {
	used := len(e.db.ReviewCandidates)
	if used+len(e.active) < maxReviewCandidates {
		return true
	}
	for id := range e.active {
		if a := e.openAttempt(id); a != nil && a.Status == "running" && a.ReviewSource != 0 {
			used++
		}
	}
	return used < maxReviewCandidates
}

// Revoke the one-shot grant even if settings did not change. The original
// digest must still match unmodified content at the original source attempt.
// The caller saves the failed attempt and returned candidate together.
func (e *Engine) returnLimitedReview(job Task, current *Task, a *AttemptRecord) bool {
	if job.reviewDraft == nil || e.db.Mode != "live" || e.fault != nil || e.db.needsReview() ||
		current.Status != "running" || current.Attempt != job.Attempt || current.Cost != job.Cost ||
		a == nil || a.Status != "running" || a.Replay || a.Simulated || a.Attempt != job.Attempt ||
		a.ReviewSource == 0 || int(a.ReviewSource) != job.Attempt-1 || a.Calls != 0 || a.Cost != 0 || a.Estimated ||
		len(e.db.ReviewCandidates) >= maxReviewCandidates {
		return false
	}
	for _, call := range e.db.Inflight {
		if call.TaskID == job.ID {
			return false
		}
	}
	if _, ok := e.db.ReviewCandidates[job.ID]; ok {
		return false
	}
	c := *job.reviewDraft
	previous := *current
	previous.Attempt--
	if !accessDigest.MatchString(c.AuthorizedRevision) || e.hideTaskContent(current, nil) || !e.reviewReady(&previous, c) {
		return false
	}
	c.AuthorizedRevision = ""
	current.Attempt = previous.Attempt
	current.Next = time.Time{}
	e.db.ReviewCandidates[job.ID] = c
	return true
}
