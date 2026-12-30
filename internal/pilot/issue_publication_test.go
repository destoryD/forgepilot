package pilot

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func approvedIssue(t *testing.T, repair bool) (*Engine, *recorder, *Task, string) {
	t.Helper()
	var e *Engine
	var r *recorder
	if repair {
		e, r, _ = queuedCorrection(t)
	} else {
		e, r = liveHarness(t)
	}
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || job.ApprovalID == "" || job.Cost <= 0 {
		t.Fatal("missing reviewed Issue patch", job.Status, job.Error)
	}
	approval := job.ApprovalID
	if err := e.Decide(job.ID, approval, "approve", ""); err != nil {
		t.Fatal(err)
	}
	publicationSnapshot(t, e, job.ID, forge.PublicationProof{Stage: "ready", Digest: job.JournalDigest})
	return e, r, job, approval
}

func TestIssuePublicationWithdrawAndReapprove(t *testing.T) {
	for _, kind := range []string{"initial", "repair"} {
		t.Run(kind, func(t *testing.T) {
			e, r, job, approval := approvedIssue(t, kind == "repair")
			id, cost, checksum := job.ID, job.Cost, job.JournalDigest
			number, head, pin := job.Number, job.Head, e.db.Bindings[id]
			requests, calls, writes, prs := len(r.requested), len(job.Calls), len(r.publications), e.db.PRs
			reader := &checkedIssues{Forge: r, before: func(int, *forge.Issue) error { return forge.ErrIssueChanged }}
			e.forge = reader
			for i := 1; i <= 2; i++ {
				if !e.step(t.Context()) || job.Status != "awaiting_approval" || job.ApprovalID == "" || job.ApprovalID == approval ||
					!job.Next.IsZero() || job.JournalDigest != checksum || digest(e.db.Pending[id]) != checksum || len(e.db.Proofs) != 0 ||
					job.Number != number || job.Head != head || e.db.Bindings[id] != pin || !e.holdsTaskKey(job) ||
					job.Cost != cost || e.db.Spent != cost || len(job.Calls) != calls || len(r.requested) != requests ||
					e.db.PRs != prs || len(r.publications) != writes || int(reader.count.Load()) != i ||
					e.step(t.Context()) || e.Action(id, "retry") == nil || e.Action(id, "archive") == nil {
					t.Fatal("withdrawal failed to preserve the exact reviewed patch", job.Status, job.Error)
				}
				if n, err := e.Scan(t.Context(), "issue"); n != 0 || err != nil {
					t.Fatal("duplicate scan after revocation", n, err)
				}
				saved := readCallState(t, callSnapshot(t, e))
				h := saved.History[id]
				last := h[len(h)-1]
				if !last.Replay || last.Status != "awaiting_approval" || last.Calls != 0 || last.Cost != 0 ||
					h[len(h)-2].Decision != "approve" || len(saved.Inflight) != 0 || len(saved.Proofs) != 0 {
					t.Fatal("incorrect durable approval history")
				}
				next := job.ApprovalID
				e = reopenPublication(t, e, reader, r)
				job = e.find(id)
				if e.step(t.Context()) || job.ApprovalID != next || e.Decide(id, approval, "approve", "") == nil ||
					e.Decide(id, approval, "reject", "old") == nil || e.Decide(id, next, "approve", "") != nil ||
					int(reader.count.Load()) != i {
					t.Fatal("reused stale approval or contacted GitHub outside the worker")
				}
				approval = next
			}
			reader.before = nil
			if !e.step(t.Context()) || job.Status != "pr_open" || len(r.publications) != writes+1 || digest(r.publications[writes]) != checksum ||
				r.publications[writes].ExpectedPR != number || r.publications[writes].ExpectedHead != head ||
				job.Cost != cost || len(job.Calls) != calls || len(r.requested) != requests || reader.count.Load() != 3 ||
				len(e.db.Pending)+len(e.db.Proofs) != 0 || e.db.PRs != 1 || job.JournalDigest != "" {
				t.Fatal("fresh approval failed to publish the identical patch", job.Status, job.Error)
			}
			callSnapshot(t, e)
		})
	}
}

func TestIssuePublicationFailureAndRejection(t *testing.T) {
	for _, mode := range []string{"edited-title", "edited-body", "wrong-number", "missing-number", "denied", "transport", "timeout", "disabled", "label-race"} {
		t.Run(mode, func(t *testing.T) {
			e, r, job, approval := approvedIssue(t, false)
			cost, checksum := job.Cost, job.JournalDigest
			const private = "sensitive untrusted Issue content"
			reader := &checkedIssues{Forge: r, before: func(_ int, i *forge.Issue) error {
				switch mode {
				case "edited-title":
					i.Title = private
				case "edited-body":
					i.Body = private
				case "wrong-number":
					i.Number++
				case "denied":
					return forge.ErrIssueDenied
				case "transport":
					return errors.New(private)
				case "timeout":
					return context.DeadlineExceeded
				case "label-race":
					applyPolicy(t, e, `{"issue_label":"changed"}`)
				}
				return nil
			}}
			expected := int32(1)
			if mode == "disabled" {
				applyPolicy(t, e, `{"scanners":["ci"]}`)
				expected = 0
			} else if mode == "missing-number" {
				job.IssueNumber = 0
				expected = 0
			}
			e.forge = reader
			if !e.step(t.Context()) || reader.count.Load() != expected || job.Status != "awaiting_approval" || job.ApprovalID == approval ||
				job.JournalDigest != checksum || digest(e.db.Pending[job.ID]) != checksum || len(e.db.Proofs) != 0 ||
				len(r.publications) != 0 || job.ReservedPR || e.db.PRs != 0 || job.Cost != cost || e.step(t.Context()) ||
				bytes.Contains(callSnapshot(t, e), []byte(private)) {
				t.Fatal("approval was not safely withdrawn", job.Status, job.Error)
			}
			if err := e.Decide(job.ID, job.ApprovalID, "reject", "withdrawn"); err != nil || job.Status != "failed" ||
				job.ApprovalID != "" || job.JournalDigest != "" || len(e.db.Pending)+len(e.db.Proofs) != 0 || e.Action(job.ID, "archive") != nil {
				t.Fatal("operator could not release the unsent patch", err)
			}
			callSnapshot(t, e)
		})
	}
}

type coolingIssue struct {
	*checkedIssues
	limit error
}

func (r *coolingIssue) RateLimit() error { return r.limit }

func TestIssuePublicationRateLimit(t *testing.T) {
	e, r, job, approval := approvedIssue(t, false)
	reader := &coolingIssue{checkedIssues: &checkedIssues{Forge: r}}
	reader.before = func(_ int, _ *forge.Issue) error {
		reader.limit = &forge.RateLimitError{RetryAt: now().Add(time.Minute)}
		return reader.limit
	}
	e.forge = reader
	if !e.step(t.Context()) || job.Status != "awaiting_approval" || job.ApprovalID == approval || reader.count.Load() != 1 ||
		len(r.publications) != 0 || !strings.Contains(job.Logs[len(job.Logs)-1].Message, "限流") || e.db.PRs != 0 {
		t.Fatal("rate limited check did not withdraw approval")
	}
	limit := reader.limit
	reader.limit = nil
	if e.step(t.Context()) || e.Decide(job.ID, job.ApprovalID, "approve", "") != nil {
		t.Fatal("shared cooldown expiry retried automatically")
	}
	reader.limit = limit
	if e.step(t.Context()) || reader.count.Load() != 1 || len(r.publications) != 0 {
		t.Fatal("manual approval bypassed shared cooldown")
	}
	reader.limit, reader.before = nil, nil
	if !e.step(t.Context()) || job.Status != "pr_open" || reader.count.Load() != 2 || len(r.publications) != 1 || len(r.requested) != 1 {
		t.Fatal("reapproved patch did not publish after shared cooldown")
	}
}

func TestIssuePublicationLatePolicyChange(t *testing.T) {
	e, r := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	s := &scriptedPublisher{recorder: r}
	e.forge = s
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" {
		t.Fatal("missing reviewed patch")
	}
	old, checksum := job.ApprovalID, job.JournalDigest
	if err := e.Decide(job.ID, old, "approve", ""); err != nil {
		t.Fatal(err)
	}
	saveCalls := 0
	s.publish = func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
		applyPolicy(t, e, `{"scanners":["ci"]}`)
		ref, _ := publicationStages(p)
		saveCalls++
		err := save(ref)
		if err == nil {
			t.Fatal("ref checkpoint advanced under a disabled Issue policy")
		}
		return forge.Pull{}, err
	}
	if !e.step(t.Context()) || saveCalls != 1 || job.Status != "awaiting_approval" || job.ApprovalID == old ||
		job.JournalDigest != checksum || len(e.db.Proofs) != 0 || len(r.requested) != 1 || e.step(t.Context()) {
		t.Fatal("late policy change did not stop publication", job.Status, job.Error)
	}
	callSnapshot(t, e)
}

func TestIssuePublicationWithdrawalRequiresExactProof(t *testing.T) {
	e, _, current, _ := approvedIssue(t, false)
	_, job := callJob(t, e)
	id := job.ID
	ready := e.db.Proofs[id]
	stop := &issuePublicationStop{proof: ready, reason: "withdrawn"}
	for _, stage := range []string{"ref", "create", "patch", "legacy", ""} {
		other := ready
		other.Stage = stage
		e.db.Proofs[id] = other
		if e.withdrawIssueApproval(job, current, stop) || e.db.Proofs[id] != other || current.ApprovalID != "" {
			t.Fatal("recalled a different publication stage", stage)
		}
	}
	e.db.Proofs[id] = ready
	changed := job
	changed.Attempt++
	if e.withdrawIssueApproval(changed, current, stop) {
		t.Fatal("recalled a different attempt")
	}
	p := e.db.Pending[id]
	edited := p
	edited.Body += "edited"
	e.db.Pending[id] = edited
	if e.withdrawIssueApproval(job, current, stop) {
		t.Fatal("recalled an unverified patch")
	}
	e.db.Pending[id] = p
	e.path = filepath.Join(t.TempDir(), "missing", "state")
	if e.withdrawIssueApproval(job, current, stop) || e.fault == nil || !e.db.Paused || e.db.Proofs[id] != ready ||
		current.ApprovalID != "" || current.Status != "running" || e.openAttempt(id) == nil {
		t.Fatal("storage failure lost the previous proof")
	}
}
