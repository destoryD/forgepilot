package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"forgepilot/internal/agent"
)

// A saved proposal is untrusted input for another complete test and review.
// It carries no publication authority and never occupies Pending or Proofs.
type reviewCandidate struct {
	SourceAttempt      int               `json:"source_attempt"`
	BaseSHA            string            `json:"base_sha"`
	Changes            map[string]string `json:"changes"`
	InputBytes         reviewInputSize   `json:"review_input_bytes,omitempty"`
	Digest             string            `json:"digest"`
	AuthorizedRevision string            `json:"authorized_revision,omitempty"`
}
type reviewCandidates map[string]reviewCandidate
type sourceAttempt int
type reviewPause bool
type reviewInputSize int

const (
	maxReviewCandidates = 32
	maxReviewBytes      = 512 << 10
)

var errReviewStorage = errors.New("invalid saved review candidate")

// Absence means a legacy candidate without a measurement. Explicit zero
// or null would silently disable the context check on a newer record.
func (v *reviewInputSize) UnmarshalJSON(raw []byte) error {
	var n int
	if json.Unmarshal(raw, &n) != nil || n < 1 || n > agent.ReviewInputOverflow {
		return errReviewStorage
	}
	*v = reviewInputSize(n)
	return nil
}

func (v *sourceAttempt) UnmarshalJSON(raw []byte) error {
	var n *int
	if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 {
		return errReviewStorage
	}
	*v = sourceAttempt(*n)
	return nil
}

func (v *reviewPause) UnmarshalJSON(raw []byte) error {
	var b *bool
	if json.Unmarshal(raw, &b) != nil || b == nil {
		return errors.New("pause_review_failure must be true or false")
	}
	*v = reviewPause(*b)
	return nil
}

func (m *reviewCandidates) UnmarshalJSON(raw []byte) error {
	type stored reviewCandidates
	var out stored
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || out == nil || len(out) > maxReviewCandidates {
		return errReviewStorage
	}
	// Explicit empty/null authorization must never clear a queued decision.
	var entries map[string]struct {
		Revision json.RawMessage `json:"authorized_revision"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return errReviewStorage
	}
	for id, e := range entries {
		if e.Revision != nil && !accessDigest.MatchString(out[id].AuthorizedRevision) {
			return errReviewStorage
		}
	}
	*m = reviewCandidates(out)
	return nil
}

// Include exact bytes and the source task. Rendered diffs normalize line
// endings and cannot be used to reconstruct a patch or authenticate it.
func (c reviewCandidate) checksum(t *Task) string {
	deps := t.DependsOn
	if len(deps) == 0 {
		deps = nil
	} // omitempty on the task survives a restart
	original := digest([]any{c.SourceAttempt, c.BaseSHA, c.Changes, t.ID, t.Key, t.Repo, t.Base, t.Branch, t.Source, t.IssueNumber,
		t.Title, t.Description, t.Feedback, t.Files, t.Diff, t.Summary, t.GoalID, deps, t.PathInfo})
	if c.InputBytes == 0 {
		return original
	}
	return digest([]any{"review-input-v1", original, c.InputBytes})
}

func (c reviewCandidate) matches(t *Task) bool {
	if c.SourceAttempt < 1 || c.SourceAttempt != t.Attempt || !legacyHead.MatchString(c.BaseSHA) || c.BaseSHA == strings.Repeat("0", 40) ||
		len(c.Changes) == 0 || len(c.Changes) > 50 || !slices.Equal(t.Files, names(c.Changes)) ||
		t.Number != 0 || t.Head != "" || t.PR != "" || t.Archived || t.ReservedPR || t.ApprovalID != "" || t.JournalDigest != "" || t.ManualRepair ||
		t.Diff == "" || len(t.Diff) > 256<<10 || strings.TrimSpace(t.Summary) == "" || len(t.Summary) > 2048 || !accessDigest.MatchString(t.PathInfo.Scope) ||
		c.InputBytes < 0 || c.InputBytes > agent.ReviewInputOverflow || !accessDigest.MatchString(c.Digest) {
		return false
	}
	total := 0
	for name, body := range c.Changes {
		if !safeName(name) || len(body) > maxReviewBytes || !utf8.ValidString(body) || strings.TrimSpace(body) == "" || strings.ContainsRune(body, 0) {
			return false
		}
		total += len(name) + len(body)
		if total > maxReviewBytes {
			return false
		}
	}
	raw, err := json.Marshal(c.Changes)
	return err == nil && len(raw) <= maxReviewBytes && c.checksum(t) == c.Digest
}

func (s *State) validateReviewCandidates() error {
	if s.ReviewCandidates != nil && (s.Mode != "live" || s.Schema < 9 || len(s.ReviewCandidates) > maxReviewCandidates) {
		return errReviewStorage
	}
	n := 0
	for _, t := range s.Tasks {
		if !s.validReviewStop(t) {
			return errReviewStop
		}
		c, ok := s.ReviewCandidates[t.ID]
		if !ok {
			if t.ReviewSource != 0 {
				return errReviewStorage
			}
			continue
		}
		n++
		if c.InputBytes != 0 && s.Schema < 10 || !c.matches(t) {
			return errReviewStorage
		}
		switch t.Status {
		case "queued":
			if int(t.ReviewSource) != t.Attempt || t.Max != t.Attempt+1 || !accessDigest.MatchString(c.AuthorizedRevision) {
				return errReviewStorage
			}
		case "failed":
			if t.ReviewSource != 0 || c.AuthorizedRevision != "" {
				return errReviewStorage
			}
		default:
			return errReviewStorage
		}
	}
	if n != len(s.ReviewCandidates) {
		return errReviewStorage
	}
	return nil
}

func (e *Engine) initializeReviewCandidates() {
	if e.db.Mode != "live" {
		return
	}
	if e.db.ReviewCandidates == nil {
		e.db.ReviewCandidates = make(reviewCandidates)
		return
	}
	revision := e.revision()
	var estimates routeEstimates
	for _, t := range e.db.Tasks {
		c, ok := e.db.ReviewCandidates[t.ID]
		if !ok || c.AuthorizedRevision == "" {
			continue
		}
		if estimates.prices == nil {
			estimates = e.cfg.routeEstimates()
		}
		choice := estimates.forTask(t, false)
		if e.db.needsReview() || c.AuthorizedRevision != estimates.reviewRevision(revision, t.Feedback != "", choice) {
			e.invalidateReview(t, c)
			continue
		}
		// Retire grants that cannot fit even on an empty day or with
		// the current reviewer prompts. Do not consume the draft.
		if reason, _ := e.cfg.reviewBlock(t, c, choice); reason != "" {
			e.stopQueuedReview(t, c, reason)
		}
	}
}

func (e *Engine) invalidateReview(t *Task, c reviewCandidate) {
	e.stopQueuedReview(t, c, "配置已变化、重审报价已更新或备份已还原，请重新确认复测和审查费用")
}

func (e *Engine) stopQueuedReview(t *Task, c reviewCandidate, reason string) {
	c.AuthorizedRevision = ""
	e.db.ReviewCandidates[t.ID] = c
	t.Paused = false
	t.fail(reason)
}

func (e *Engine) reviewDataAllowed(t *Task, changes map[string]string, r Repo) bool {
	if changedPathScope(r, t) || !taskPathsAllowed(r, t) {
		return false
	}
	check := func(text string) bool {
		return !attemptSensitive.MatchString(text) && !e.containsModelCredential(text) && !namesExcludedPath(r, text)
	}
	for _, text := range []string{t.Title, t.Description, t.Summary, t.Diff, t.Feedback} {
		if !check(text) {
			return false
		}
	}
	for path, body := range changes {
		if !allowed(r, path) || !check(path) || !check(body) {
			return false
		}
	}
	return true
}

// Retention requires every failed branch to be a local seat timeout, a
// temporary provider failure or a definite pre-dispatch SDK rejection. A
// refusal, billed failure, malformed answer or uncertain write vetoes
// retention for the entire wave, including parallel or fallback roles.
func temporaryReviewFailure(err error) bool {
	if err == nil || agent.UncertainResult(err) {
		return false
	}
	if err == errModelSeatTimeout || err == agent.ErrSDKBindingMismatch || agent.SDKRejection(err) == agent.ErrSDKRejected {
		return true
	}
	switch v := err.(type) {
	case *temporaryReviewerError:
		return true
	case interface{ Unwrap() []error }:
		list := v.Unwrap()
		if len(list) == 0 {
			return false
		}
		for _, child := range list {
			if !temporaryReviewFailure(child) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		return temporaryReviewFailure(v.Unwrap())
	}
	return false
}

type temporaryReviewerError struct{ error }

func (e *temporaryReviewerError) Unwrap() error { return e.error }

func (e *Engine) retainReview(t *Task, c *reviewCandidate) bool {
	if c == nil || e.db.Mode != "live" || e.db.needsReview() || !e.reviewSpaceAvailable() ||
		e.disabled(t.Repo) || e.hideTaskContent(t, nil) {
		return false
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || !e.reviewDataAllowed(t, c.Changes, r) {
		return false
	}
	c.Digest = c.checksum(t)
	if !c.matches(t) {
		return false
	}
	c.Changes = maps.Clone(c.Changes)
	e.db.ReviewCandidates[t.ID] = *c
	return true
}
