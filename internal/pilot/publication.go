package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"forgepilot/internal/forge"
)

// Each authorized live publication has exactly one private record. Absence
// must never be interpreted as permission to repeat a previous write.
type publicationProofs map[string]forge.PublicationProof

var (
	errLegacyPublication = errors.New("旧版发布进度无法确认，已锁定自动重放。请人工核对任务分支、提交和 PR")
	errInvalidProof      = errors.New("invalid publication recovery state")
)

func (m *publicationProofs) UnmarshalJSON(data []byte) error {
	var rows map[string]map[string]json.RawMessage
	if json.Unmarshal(data, &rows) != nil || rows == nil {
		return errInvalidProof
	}
	for _, row := range rows {
		if row == nil {
			return errInvalidProof
		}
		for _, v := range row {
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return errInvalidProof
			}
		}
	}
	var out map[string]forge.PublicationProof
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil {
		return errInvalidProof
	}
	*m = out
	return nil
}

func (s *State) validatePublicationProofs() error {
	if s.Schema < 6 || s.Mode != "live" {
		if len(s.Proofs) != 0 {
			return errInvalidProof
		}
		return nil
	}
	count := 0
	for _, t := range s.Tasks {
		p, pending := s.Pending[t.ID]
		if !pending || t.Status == "awaiting_approval" {
			continue
		}
		count++
		q, ok := s.Proofs[t.ID]
		if !ok || q.Digest != t.JournalDigest {
			return errInvalidProof
		}
		switch q.Stage {
		case "legacy", "ready":
			if q != (forge.PublicationProof{Stage: q.Stage, Digest: t.JournalDigest}) || q.Stage == "legacy" && t.Status != "failed" {
				return errInvalidProof
			}
		default:
			if q.Validate(p) != nil {
				return errInvalidProof
			}
		}
	}
	if len(s.Proofs) != count {
		return errInvalidProof
	}
	return nil
}

// Old pending entries may already have reached GitHub. Even a queued job
// could have lost a response and entered retry backoff. An entry still
// awaiting human approval, however, has never been authorized to publish.
func (e *Engine) initializePublicationProofs() {
	if e.db.Proofs == nil {
		e.db.Proofs = make(publicationProofs)
	}
	if e.db.Schema >= 6 || e.db.Mode != "live" {
		return
	}
	for _, t := range e.db.Tasks {
		if _, ok := e.db.Pending[t.ID]; !ok || t.Status == "awaiting_approval" {
			continue
		}
		t.Paused = false
		t.fail(errLegacyPublication.Error())
		e.db.Proofs[t.ID] = forge.PublicationProof{Stage: "legacy", Digest: t.JournalDigest}
	}
}

func (e *Engine) readyPublication(t *Task) {
	if e.db.Mode == "live" {
		e.db.Proofs[t.ID] = forge.PublicationProof{Stage: "ready", Digest: t.JournalDigest}
	}
}

// savePublication is called synchronously before a ref write and then
// before a PR write. Do not hold the engine lock across a network operation.
func (e *Engine) savePublication(ctx context.Context, job Task, before, next forge.PublicationProof) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	t := e.find(job.ID)
	pub, ok := e.db.Pending[job.ID]
	if !ok || t == nil || t.Status != "publishing" || t.Attempt != job.Attempt || e.active[job.ID] == nil ||
		t.JournalDigest != next.Digest || e.db.Proofs[job.ID] != before || next.Validate(pub) != nil {
		return forge.ErrPublicationConflict
	}
	prev := before
	if prev.Stage == "ready" {
		// Configuration may have changed while GitHub prepared the commit.
		// Never advance the ref checkpoint under an obsolete Issue policy.
		if err := e.issuePolicyLocked(job); err != nil {
			return stopIssuePublication(before, err)
		}
		prev = forge.PublicationProof{}
	} else if prev.Stage == "ref" {
		// A ref may have been sent. Preserve its proof, even on revocation.
		if err := e.issuePolicyLocked(job); err != nil {
			return err
		}
	}
	if !prev.CanAdvance(next) || e.disabled(t.Repo) || e.db.Bindings[t.ID] != job.binding || !job.binding.admits(pub, next) {
		return forge.ErrPublicationConflict
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || r.Base != pub.Base || e.hideTaskContent(t, nil) {
		return forge.ErrPublicationConflict
	}
	if diff, _, err := measurePatch(e.cfg, r, pub.Original, pub.Changes, t.Diff); err != nil || diff != t.Diff {
		return forge.ErrPublicationConflict
	}
	e.db.Proofs[t.ID] = next
	if err := e.save(); err != nil {
		e.db.Proofs[t.ID] = before
		return errors.New("发布进度保存失败，调度已暂停")
	}
	return nil
}

func (e *Engine) publish(ctx context.Context, t Task, pub forge.Publication, res *result) error {
	e.mu.Lock()
	stored := e.db.Proofs[t.ID]
	valid := e.db.Bindings[t.ID] == t.binding && t.binding.admits(pub, stored)
	var policy error
	if stored.Stage == "ready" {
		policy = e.issuePolicyLocked(t)
	}
	e.mu.Unlock()
	if !valid {
		res.permanent = true
		return errPRReplaced
	}
	checkpoint := stored
	if stored.Stage == "ready" && stored == (forge.PublicationProof{Stage: "ready", Digest: digest(pub)}) {
		if policy != nil {
			return stopIssuePublication(stored, policy)
		}
		checkpoint = forge.PublicationProof{}
	} else if stored.Validate(pub) != nil {
		res.permanent = true
		return errors.New("发布记录与进度不匹配，已停止写入")
	}
	save := func(next forge.PublicationProof) error {
		if err := e.savePublication(ctx, t, stored, next); err != nil {
			return err
		}
		stored = next
		return nil
	}
	if t.Source == "issue" && (stored.Stage == "ready" || stored.Stage == "ref") {
		ctx = forge.WithPublicationGuard(ctx, func(ctx context.Context, op forge.PublicationWrite) error {
			return e.guardIssueWrite(ctx, t, stored, op)
		})
	}
	pr, err := e.forge.PublishTracked(ctx, pub, checkpoint, save)
	if errors.Is(err, forge.ErrPublicationConflict) && stored.Stage == "ready" && pub.ExpectedPR > 0 {
		res.unsent = e.checkUnsentCorrection(ctx, t, stored)
	}
	// Once a ref write could have occurred, even an obsolete base must
	// never cause a new proposal or discard the current journal.
	obsolete := errors.Is(err, forge.ErrBaseChanged) || errors.Is(err, forge.ErrNoProgress)
	res.obsoleteJournal = obsolete && stored.Stage == "ready"
	if errors.Is(err, forge.ErrNoProgress) || errors.Is(err, forge.ErrPublicationConflict) || obsolete && !res.obsoleteJournal {
		res.permanent = true
	}
	if err != nil {
		return fmt.Errorf("发布失败: %w", err)
	}
	if pr.RepoID <= 0 || pr.PRID <= 0 || stored.RepoID > 0 && stored.RepoID != pr.RepoID || stored.PRID > 0 && stored.PRID != pr.PRID ||
		pub.ExpectedPR > 0 && (t.binding.PRID != pr.PRID || t.binding.RepoID != pr.RepoID) ||
		pr.Number <= 0 || pr.URL == "" || pr.HeadSHA == "" || stored.HeadSHA != "" && pr.HeadSHA != stored.HeadSHA ||
		pub.ExpectedPR != 0 && pr.Number != pub.ExpectedPR ||
		pr.Terminal != "" && (pr.Terminal != "closed" && pr.Terminal != "merged" || stored.Stage == "ready" || stored.Stage == "ref" && pub.ExpectedPR == 0) {
		res.permanent = true
		return forge.ErrPublicationConflict
	}
	res.pr = pr
	return nil
}

// A closed original PR is different from a successful publication. Only a
// ready proof guarantees no ref write was attempted for this correction.
type unsentCorrection struct {
	proof forge.PublicationProof
	state string
}

func (e *Engine) checkUnsentCorrection(ctx context.Context, t Task, proof forge.PublicationProof) *unsentCorrection {
	r, ok := t.dispatch.repo(t.Repo)
	if !ok || ctx.Err() != nil || !t.binding.valid() || t.Number <= 0 || !validPullSHA(t.Head) || t.Base != r.Base {
		return nil
	}
	sub, stop := context.WithTimeout(ctx, time.Duration(t.dispatch.Workflow.effective().PollTimeout)*time.Second)
	defer stop()
	s, err := e.readPullIdentity(sub, r, t.Number)
	if err != nil || sub.Err() != nil || s.State != "closed" && s.State != "merged" ||
		s.Failed || s.Conflict || s.ChangesRequested || s.MergeabilityUnknown ||
		!t.binding.matches(s) || s.HeadSHA != t.Head || s.HeadRef != t.Branch || s.BaseRef != t.Base || !validPullSHA(s.BaseSHA) {
		return nil
	}
	return &unsentCorrection{proof, s.State}
}

// Caller holds the worker completion lock. Keep the original PR identity,
// published files and call charges. Never attribute the new patch to it.
func (e *Engine) finishUnsentCorrection(job Task, t *Task, result unsentCorrection) bool {
	p, ok := e.db.Pending[job.ID]
	a := e.openAttempt(job.ID)
	if !ok || e.fault != nil || e.db.needsReview() || t.Status != "publishing" || t.Attempt != job.Attempt ||
		a == nil || a.Attempt != job.Attempt || e.disabled(t.Repo) || e.hideTaskContent(t, nil) ||
		t.Repo != job.Repo || t.Base != job.Base || t.Branch != job.Branch || t.Head != job.Head || t.Number != job.Number ||
		e.db.Bindings[t.ID] != job.binding || result.proof.Stage != "ready" || e.db.Proofs[t.ID] != result.proof ||
		t.JournalDigest != result.proof.Digest || digest(p) != t.JournalDigest || !job.binding.admits(p, result.proof) {
		return false
	}
	old, record := *t, *a
	t.Logs = slices.Clone(t.Logs)
	delete(e.db.Pending, t.ID)
	delete(e.db.Proofs, t.ID)
	t.JournalDigest, t.Diff, t.Feedback, t.Error = "", "", "", ""
	t.Next = time.Time{}
	t.Files = slices.Clone(t.PathInfo.Published)
	t.Summary = "原 PR 已关闭，本轮返修未发布"
	if result.state == "merged" {
		t.Summary = "原 PR 已合并，本轮返修未发布"
	}
	t.move(result.state, t.Summary)
	if !a.Hidden && len(a.Files) > 0 {
		a.Summary = t.Summary
	}
	e.finishAttempt(t, nil, false)
	if e.save() != nil {
		*t, *a = old, record
		e.db.Pending[t.ID], e.db.Proofs[t.ID] = p, result.proof
		return false
	}
	return true
}
