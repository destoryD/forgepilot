package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func TestPullIdentityDurableGuard(t *testing.T) {
	for _, which := range []string{"repo", "pr", "both", "missing"} {
		t.Run(which, func(t *testing.T) {
			e, f := liveHarness(t)
			ctx := t.Context()
			if !e.step(ctx) {
				t.Fatal("no initial publication")
			}
			x := reopenPublication(t, e, f, f)
			job := x.db.Tasks[0]
			if x.db.Bindings[job.ID] != (PullIdentity{17, 123}) {
				t.Fatal("lost immutable PR identity")
			}
			for _, view := range []string{"full", "report", "summary"} {
				public, err := x.StateView(AdminEntry(), view, "")
				if err != nil || bytes.Contains(public.Body, []byte("pr_bindings")) {
					t.Fatal("disclosed PR binding map", view, err)
				}
			}
			f.status = taskSignal(job, "merged", "")
			switch which {
			case "repo":
				f.status.RepoID++
			case "pr":
				f.status.PRID++
			case "both":
				f.status.RepoID++
				f.status.PRID++
			default:
				f.status.RepoID = 0
			}
			if !errors.Is(x.SyncPRs(ctx, job.ID), errPRReplaced) || job.Status != "pr_open" {
				t.Fatal("replacement unlocked task")
			}
			f.status = taskSignal(job, "failed", "tests")
			if err := x.SyncPRs(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
			job.Next = time.Time{}
			f.status.PRID++
			if !x.step(ctx) || job.Status != "failed" || job.Error != errPRReplaced.Error() || len(f.requested) != 1 || len(f.publications) != 1 {
				t.Fatal("identity change during backoff spent budget or wrote", job.Status, job.Error)
			}
			if x.Action(job.ID, "retry") != nil || !x.step(ctx) || len(f.requested) != 1 || job.Status != "failed" {
				t.Fatal("manual retry bypassed identity")
			}
		})
	}
}

func legacyPull(t *testing.T, stage string) (*Engine, *recorder, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	ctx := t.Context()
	if !e.step(ctx) {
		t.Fatal("initial publication")
	}
	task := e.db.Tasks[0]
	task.Head = strings.Repeat("a", 40)
	if stage != "pr_open" {
		f.status = taskSignal(task, "failed", "CI")
		if err := e.SyncPRs(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		task.Next = time.Time{}
		if stage == "cancelled" {
			if err := e.Action(task.ID, "cancel"); err != nil {
				t.Fatal(err)
			}
		}
		if stage == "awaiting_approval" || stage == "ready" || stage == "patch" {
			applyPolicy(t, e, `{"require_approval":true}`)
			if !e.step(ctx) || task.Status != "awaiting_approval" {
				t.Fatal("missing approval", task.Status, task.Error)
			}
			if stage != "awaiting_approval" {
				if err := e.Decide(task.ID, task.ApprovalID, "approve", ""); err != nil {
					t.Fatal(err)
				}
			}
			pub := e.db.Pending[task.ID]
			if pub.ExpectedRepoID != 17 || pub.ExpectedPRID != 123 {
				t.Fatal("missing correction pin")
			}
			// Reproduce the exact pre-binding journal and proof.
			pub.BaseSHA = strings.Repeat("b", 40)
			pub.ExpectedRepoID, pub.ExpectedPRID = 0, 0
			e.db.Pending[task.ID] = pub
			task.JournalDigest = digest(pub)
			if stage == "ready" {
				e.readyPublication(task)
			}
			if stage == "patch" {
				_, proof := publicationStages(pub)
				e.db.Proofs[task.ID] = proof
			}
		}
	}
	f.status = taskSignal(task, "open", "")
	e.db.Bindings = nil
	e.db.Schema = 7
	omitClaimSettings(&e.db)
	raw := encodeCallState(t, e.db)
	if err := CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal("legacy validation", err)
	}
	x, _ := bootCallSnapshot(t, e, raw)
	x.forge = f
	x.models = f
	backup, err := os.ReadFile(x.path + ".v7.bak")
	if err != nil || !bytes.Equal(backup, raw) {
		t.Fatal("migration backup changed", err)
	}
	return x, f, x.find(task.ID)
}

func TestPullIdentityLegacyAuthorization(t *testing.T) {
	for _, stage := range []string{"pr_open", "queued", "cancelled", "awaiting_approval", "ready", "patch"} {
		t.Run(stage, func(t *testing.T) {
			e, f, job := legacyPull(t, stage)
			ctx := t.Context()
			if stage == "patch" {
				if e.db.Bindings[job.ID] != (PullIdentity{17, 123}) || e.identityStage(job) != "verified" || e.validateState() != nil {
					t.Fatal("lost verified legacy proof")
				}
				if _, err := e.PreviewPullIdentity(ctx, job.ID); err == nil {
					t.Fatal("offered to replace proven identity")
				}
				return
			}
			before := job.ApprovalID
			if e.identityStage(job) != "legacy" || e.step(ctx) || e.Action(job.ID, "retry") != errPRBinding || e.Action(job.ID, "resume") != errPRBinding {
				t.Fatal("legacy task bypassed guard")
			}
			if (stage == "awaiting_approval" || stage == "ready") && (job.Status != "awaiting_approval" || before == "" || e.Decide(job.ID, before, "approve", "") != errPRBinding) {
				t.Fatal("unbound approval accepted")
			}
			if stage == "pr_open" && !errors.Is(e.SyncPRs(ctx, job.ID), errPRBinding) {
				t.Fatal("unbound sync allowed")
			}
			preview, err := e.PreviewPullIdentity(ctx, job.ID)
			if err != nil || preview.RepoID != 17 || preview.PRID != 123 || !e.unbound(job) {
				t.Fatal("invalid preview", err, preview)
			}
			input := IdentityConfirmation{Revision: preview.Revision, Confirmed: true}
			if err = e.ConfirmPullIdentity(ctx, job.ID, input); err != nil {
				t.Fatal(err)
			}
			if e.unbound(job) || e.ConfirmPullIdentity(ctx, job.ID, input) == nil || len(f.publications) != 1 || e.validateState() != nil {
				t.Fatal("binding invalid or performed a write")
			}
			_, events := e.AccessList()
			if len(events) == 0 || events[0].Action != "pr.identity" || events[0].Actor != "root" {
				t.Fatal("missing audit")
			}
			x := reopenPublication(t, e, f, f)
			task := x.find(job.ID)
			if x.identityStage(task) != "verified" {
				t.Fatal("lost administrative confirmation")
			}
			switch stage {
			case "queued":
				if !task.Paused || x.step(ctx) || x.Action(job.ID, "resume") != nil {
					t.Fatal("queue resumed by confirming identity")
				}
			case "awaiting_approval", "ready":
				if before == task.ApprovalID || x.Decide(job.ID, before, "approve", "") == nil || x.Decide(job.ID, task.ApprovalID, "approve", "") != nil {
					t.Fatal("approval did not rotate")
				}
			case "pr_open", "cancelled":
				f.status.State = "merged"
				if x.SyncPRs(ctx, job.ID) != nil || task.Status != "merged" {
					t.Fatal("bound task not tracked")
				}
			}
			if stage == "awaiting_approval" || stage == "ready" {
				if !x.step(ctx) || task.Status != "pr_open" || len(f.publications) != 2 || len(f.requested) != 2 || f.publications[1].ExpectedPRID != 123 || f.publications[1].ExpectedRepoID != 17 {
					t.Fatalf("bound journal did not publish safely %s %s", task.Status, task.Error)
				}
			}
		})
	}
}

type inspectingForge struct {
	*recorder
	read func() (forge.Status, error)
}

func (f *inspectingForge) PullIdentity(context.Context, string, int) (forge.Status, error) {
	return f.read()
}

func TestPullIdentityStaleOrConcurrentConfirmation(t *testing.T) {
	e, f, job := legacyPull(t, "pr_open")
	ctx := t.Context()
	f.status.RepoID = 9007199254740993
	f.status.PRID = 9007199254740995
	preview, err := e.PreviewPullIdentity(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(preview)
	if !bytes.Contains(body, []byte(`"repo_id":"9007199254740993"`)) || !bytes.Contains(body, []byte(`"pr_id":"9007199254740995"`)) {
		t.Fatal("lossy numbers", string(body))
	}
	input := IdentityConfirmation{Revision: preview.Revision, Confirmed: true}
	f.status.PRID++
	if !errors.Is(e.ConfirmPullIdentity(ctx, job.ID, input), errStalePR) || !e.unbound(job) {
		t.Fatal("replaced PR accepted")
	}
	f.status.PRID--
	f.status.HeadSHA = strings.Repeat("b", 40)
	if !errors.Is(e.ConfirmPullIdentity(ctx, job.ID, input), errPRReplaced) {
		t.Fatal("retarget accepted")
	}
	f.status.HeadSHA = job.Head
	e.forge = &inspectingForge{recorder: f, read: func() (forge.Status, error) {
		applyPolicy(t, e, `{"require_approval":true}`)
		return f.status, nil
	}}
	if !errors.Is(e.ConfirmPullIdentity(ctx, job.ID, input), errStalePR) || !e.unbound(job) {
		t.Fatal("accepted stale policy")
	}
	e.db.RestoreReview, e.db.Paused = restoreMarker(), true
	if _, err = e.PreviewPullIdentity(ctx, job.ID); err != ErrRestoreRequired {
		t.Fatal("preview during restore")
	}
	if e.ConfirmPullIdentity(ctx, job.ID, input) != ErrRestoreRequired {
		t.Fatal("confirmation during restore")
	}
}

func TestPullIdentityCompetingConfirmations(t *testing.T) {
	e, f, task := legacyPull(t, "awaiting_approval")
	id, old := task.ID, task.ApprovalID
	p, err := e.PreviewPullIdentity(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	in := IdentityConfirmation{Revision: p.Revision, Confirmed: true}
	const contenders = 8
	ready, release := make(chan struct{}, contenders), make(chan struct{})
	results := make(chan error, contenders)
	e.forge = &inspectingForge{recorder: f, read: func() (forge.Status, error) {
		ready <- struct{}{}
		<-release
		return f.status, nil
	}}
	ctx := t.Context()
	for range contenders {
		go func() { results <- e.ConfirmPullIdentity(ctx, id, in) }()
	}
	deadline := time.After(5 * time.Second)
	for range contenders {
		select {
		case <-ready:
		case <-deadline:
			close(release)
			t.Fatal("remote read serialized under engine lock")
		}
	}
	close(release)
	accepted := 0
	for range contenders {
		if err := <-results; err == nil {
			accepted++
		} else if !errors.Is(err, errLegacyPR) {
			t.Fatal(err)
		}
	}
	x := reopenPublication(t, e, f, f)
	job := x.find(id)
	_, history := x.AccessList()
	writes := 0
	for _, entry := range history {
		if entry.Action == "pr.identity" {
			writes++
		}
	}
	if accepted != 1 || writes != 1 || job.ApprovalID == "" || job.ApprovalID == old ||
		x.unbound(job) || x.db.Pending[id].ExpectedPRID != p.PRID || x.step(ctx) || len(f.requested) != 2 || len(f.publications) != 1 {
		t.Fatal("expected one audited confirmation and a fresh approval", accepted, writes)
	}
}

func TestPullIdentityRejectDamagedBindings(t *testing.T) {
	e, _, task := legacyPull(t, "awaiting_approval")
	preview, err := e.PreviewPullIdentity(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.ConfirmPullIdentity(t.Context(), task.ID, IdentityConfirmation{Revision: preview.Revision, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	raw := encodeCallState(t, e.db)
	if err := CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	head := `{"` + task.ID + `":`
	for _, row := range []string{
		"", "null", "{}", `{"orphan":{"repo_id":17,"pr_id":123}}`,
		head + `null}`, head + `{"repo_id":17}}`, head + `{"pr_id":123}}`,
		head + `{"repo_id":17,"pr_id":null}}`, head + `{"repo_id":17,"pr_id":-123}}`,
		head + `{"repo_id":9223372036854775808,"pr_id":123}}`,
		head + `{"repo_id":17,"pr_id":124}}`, head + `{"repo_id":18,"pr_id":123}}`,
		head + `{"repo_id":17,"pr_id":123,"extra":true}}`, head + `{"repo_id":17,"pr_id":123,"pr_id":123}}`,
	} {
		if row == "" {
			delete(obj, "pr_bindings")
		} else {
			obj["pr_bindings"] = json.RawMessage(row)
		}
		corrupt, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		if CheckState("live", bytes.NewReader(corrupt)) == nil {
			t.Fatalf("accepted binding %s", row)
		}
	}
}

func TestPullIdentityStorageFault(t *testing.T) {
	e, _, job := legacyPull(t, "ready")
	preview, err := e.PreviewPullIdentity(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	original := e.path
	before := callSnapshot(t, e)
	digest, proof := job.JournalDigest, e.db.Proofs[job.ID]
	e.path = filepath.Join(t.TempDir(), "missing", "live.json")
	if e.ConfirmPullIdentity(t.Context(), job.ID, IdentityConfirmation{Revision: preview.Revision, Confirmed: true}) == nil || e.fault == nil || e.identityStage(job) != "legacy" || job.JournalDigest != digest || e.db.Proofs[job.ID] != proof || e.db.Pending[job.ID].ExpectedPRID != 0 {
		t.Fatal("half committed identity")
	}
	after, err := os.ReadFile(original)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("damaged disk state")
	}
}

func TestPullIdentityRejectUnusableLegacyTasks(t *testing.T) {
	e, _, job := legacyPull(t, "queued")
	for _, breakTask := range []func(*Task){
		func(x *Task) { x.Number = 0 }, func(x *Task) { x.Number = -1 }, func(x *Task) { x.Head = "" },
		func(x *Task) { x.PR = "" }, func(x *Task) { x.Branch = x.Base },
	} {
		old := *job
		breakTask(job)
		raw := encodeCallState(t, e.db)
		if CheckState("live", bytes.NewReader(raw)) == nil {
			t.Fatal("accepted incomplete original PR")
		}
		*job = old
	}
}

func TestPullIdentityRejectEndedLegacyProposal(t *testing.T) {
	for _, stage := range []string{"ready", "awaiting_approval"} {
		for _, state := range []string{"closed", "merged"} {
			e, f, job := legacyPull(t, stage)
			f.status.State = state
			ctx := t.Context()
			writes, calls := len(f.publications), len(f.requested)
			if _, err := e.PreviewPullIdentity(ctx, job.ID); err == nil || job.Status != "awaiting_approval" || job.ApprovalID == "" {
				t.Fatal("expected explicit rejection before reconciliation")
			}
			if err := e.Decide(job.ID, job.ApprovalID, "reject", "原 PR 已结束"); err != nil {
				t.Fatal(err)
			}
			view, err := e.PreviewPullIdentity(ctx, job.ID)
			if err != nil || view.State != state {
				t.Fatal("no terminal preview", err)
			}
			if err = e.ConfirmPullIdentity(ctx, job.ID, IdentityConfirmation{Revision: view.Revision, Confirmed: true}); err != nil {
				t.Fatal(err)
			}
			x := reopenPublication(t, e, f, f)
			if x.find(job.ID).Status != state || len(x.db.Pending) != 0 || len(x.db.Proofs) != 0 || x.step(ctx) || len(f.requested) != calls || len(f.publications) != writes {
				t.Fatal("unsafe legacy resolution", stage, state)
			}
		}
	}
}
