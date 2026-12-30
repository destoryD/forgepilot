package pilot

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Stop just after execute, before work has reacquired the completion lock.
// Only bytes already on disk are available to the next process.
func TestPublicationQuotaDurableApproval(t *testing.T) {
	for _, quota := range []bool{false, true} {
		t.Run(fmt.Sprintf("quota=%t", quota), func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, fmt.Sprintf(`{"daily_prs":1,"require_approval":%t}`, !quota))
			var finishFirst func()
			if quota {
				if err := e.Create("demo/checkout", "independent change", ""); err != nil {
					t.Fatal(err)
				}
				first, fast := callJob(t, e)
				finishFirst = func() { e.work(t.Context(), first, fast) }
			}
			ctx, job := callJob(t, e)
			if quota {
				finishFirst()
				if e.db.PRs != 1 || len(f.publications) != 1 {
					t.Fatal("last slot not taken")
				}
				quotaIndependentPatch(t, e, f)
			}
			if err := e.execute(ctx, job, &result{}); err != nil {
				t.Fatal(err)
			}
			raw := callSnapshot(t, e)
			x, remote := bootCallSnapshot(t, e, raw)
			id := job.ID
			task := x.find(id)
			record := x.db.History[id]
			patch, ok := x.db.Pending[id]
			if task.Status != "awaiting_approval" || task.ApprovalID == "" || !ok || task.JournalDigest != digest(patch) || task.ReservedPR ||
				len(record) != 1 || record[0].Status != "awaiting_approval" || record[0].Finished.IsZero() || record[0].Review == "" ||
				record[0].Calls != 2 || record[0].Cost <= 0 || record[0].Cost != task.Cost || record[0].Decision != "" {
				t.Fatalf("review was not durably awaiting approval: status=%s pending=%t attempt=%+v", task.Status, ok, record)
			}
			if _, ok := x.db.Proofs[id]; ok {
				t.Fatal("unapproved patch has publication authority")
			}
			// Reading the first snapshot directly catches recovery code that
			// would synthesize an approval after losing the original one.
			disk := readCallState(t, raw)
			if digest(disk.Pending[id]) != task.JournalDigest || digest(disk.History[id]) != digest(record) {
				t.Fatal("approval or attempt only recovered after restart")
			}
			for _, v := range disk.Tasks {
				if v.ID == id && (v.Status != "awaiting_approval" || v.ApprovalID != task.ApprovalID) {
					t.Fatal("approval identity changed at restart")
				}
			}
			spent, paid := x.db.Spent, digest(task.Calls)
			if quota {
				applyPolicy(t, x, `{"daily_prs":2}`)
			}
			if x.step(t.Context()) || x.Decide(id, task.ApprovalID, "approve", "") != nil || !x.step(t.Context()) ||
				task.Status != "pr_open" || len(remote.publications) != 1 || digest(remote.publications[0]) != digest(patch) ||
				x.db.Spent != spent || digest(task.Calls) != paid || len(remote.requested) != 0 {
				t.Fatal("approval was bypassed, lost or regenerated", task.Status, task.Error)
			}
			callSnapshot(t, x)
		})
	}
}

// Two approved replays pass admission. The first gets the last slot while
// the second is still running, before it can enter publishing.
func TestPublicationQuotaInterruptedReadyReplay(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restore=%t", restore), func(t *testing.T) {
			e, f, fast, slow := approvedQuotaPair(t, 0)
			first := quotaReplay(t, e, fast)
			ctx, job := callJob(t, e)
			first()
			if job.ID != slow.ID || slow.Status != "running" || slow.Attempt != slow.Max || slow.ReservedPR ||
				e.db.PRs != 1 || len(f.publications) != 1 || e.db.Proofs[slow.ID].Stage != "ready" {
				t.Fatal("not an unsent replay at the quota boundary")
			}
			if err := e.execute(ctx, job, &result{}); err != errNewPRLimit {
				t.Fatal("unexpected preflight", err)
			}
			raw := callSnapshot(t, e)
			if restore {
				db := readCallState(t, raw)
				db.RestoreReview, db.Paused = restoreMarker(), true
				db.RestoreReview.Source = fmt.Sprintf("%x", sha256.Sum256(raw))
				db.RestoreReview.Spent = db.Spent
				db.RestoreSource = restoreSchema(db.Schema + 1)
				raw = encodeCallState(t, db)
				if err := CheckRestoreReview("live", bytes.NewReader(raw)); err != nil {
					t.Fatal(err)
				}
			}
			x, remote := bootCallSnapshot(t, e, raw)
			id := slow.ID
			task := x.find(id)
			history := x.db.History[id]
			if x.db.Proofs[id] != e.db.Proofs[id] || digest(x.db.Pending[id]) != slow.JournalDigest ||
				task.ApprovalID != "" || task.JournalDigest != slow.JournalDigest || task.Max != slow.Max ||
				len(history) != 2 || history[0].Decision != "approve" || !history[1].Replay || history[1].Calls != 0 ||
				history[1].Cost != 0 || history[1].Finished.IsZero() || x.step(t.Context()) || len(remote.publications) != 0 {
				t.Fatal("lost proof, approval, accounting or quota gate", task.Status, history)
			}
			callSnapshot(t, x)
			if restore {
				if !x.RestoreStatus().Required || task.Attempt != slow.Attempt || task.Status != "failed" {
					t.Fatal("restore reused an interrupted attempt", task.Status, task.Attempt)
				}
				return
			}
			if task.Status != "queued" || task.Attempt != slow.Attempt-1 || task.Paused || task.ReservedPR || task.Error != "" {
				t.Fatalf("unsent replay spent its last attempt: status=%s attempt=%d max=%d error=%s", task.Status, task.Attempt, task.Max, task.Error)
			}
			// A second restart must neither refund again nor drop the approval.
			y, g := bootCallSnapshot(t, x, callSnapshot(t, x))
			if y.find(id).Attempt != task.Attempt || y.step(t.Context()) {
				t.Fatal("recovery was not idempotent")
			}
			applyPolicy(t, y, `{"daily_prs":2}`)
			if !y.step(t.Context()) || y.find(id).Status != "pr_open" || y.find(id).Attempt != slow.Attempt ||
				y.db.PRs != 2 || len(g.publications) != 1 || digest(g.publications[0]) != slow.JournalDigest ||
				len(g.requested) != 0 || digest(y.find(id).Calls) != digest(slow.Calls) || y.db.Spent != e.db.Spent || y.step(t.Context()) {
				t.Fatal("raised limit failed to release exactly the approved replay")
			}
			callSnapshot(t, y)
		})
	}
}

func TestPublicationQuotaInterruptedExclusions(t *testing.T) {
	check := func(t *testing.T, e *Engine, id string, raw []byte, status, proof string) {
		t.Helper()
		disk := readCallState(t, raw)
		var before *Task
		for _, job := range disk.Tasks {
			if job.ID == id {
				before = job
			}
		}
		if before == nil || before.Status != status || disk.Proofs[id].Stage != proof || disk.PRs != 1 {
			t.Fatal("wrong interruption boundary", status, proof)
		}
		x, g := bootCallSnapshot(t, e, raw)
		got := x.find(id)
		if got.Attempt != before.Attempt || got.Cost != before.Cost || digest(got.Calls) != digest(before.Calls) ||
			x.db.Proofs[id] != disk.Proofs[id] || x.openAttempt(id) != nil || len(g.publications)+len(g.requested) != 0 {
			t.Fatal("ordinary recovery changed the attempt or replayed a side effect", got.Status, got.Attempt)
		}
		callSnapshot(t, x)
	}
	t.Run("publishing", func(t *testing.T) {
		e, f, job, _ := approvedQuotaPair(t, 0)
		var raw []byte
		e.forge = &scriptedPublisher{recorder: f, publish: func(forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error) {
			raw = callSnapshot(t, e)
			return forge.Pull{}, errors.New("interrupted")
		}}
		if !e.step(t.Context()) || raw == nil {
			t.Fatal("missing publishing checkpoint")
		}
		check(t, e, job.ID, raw, "publishing", "ready")
	})
	t.Run("possible ref write", func(t *testing.T) {
		e, f := liveHarness(t)
		applyPolicy(t, e, `{"daily_prs":1}`)
		e.forge = &scriptedPublisher{recorder: f, publish: func(p forge.Publication, _ forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
			ref, _ := publicationStages(p)
			if err := save(ref); err != nil {
				t.Fatal(err)
			}
			return forge.Pull{}, errors.New("response lost")
		}}
		job := e.db.Tasks[0]
		if !e.step(t.Context()) || job.Status != "queued" {
			t.Fatal("missing interrupted write")
		}
		e.db.Day, job.Next = "2000-01-01", time.Time{}
		if err := e.Create(job.Repo, "other change", ""); err != nil {
			t.Fatal(err)
		}
		_, claimed := callJob(t, e)
		e.forge = f
		quotaIndependentPatch(t, e, f)
		if claimed.ID != job.ID || !e.step(t.Context()) || job.ReservedPR {
			t.Fatal("missing reconciliation race")
		}
		check(t, e, job.ID, callSnapshot(t, e), "running", "ref")
	})
	t.Run("paid", func(t *testing.T) {
		e, _ := liveHarness(t)
		applyPolicy(t, e, `{"daily_prs":1}`)
		if err := e.Create("demo/checkout", "new work", ""); err != nil {
			t.Fatal(err)
		}
		first, fast := callJob(t, e)
		ctx, job := callJob(t, e)
		e.work(t.Context(), first, fast)
		err := e.invoke(ctx, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) { return agent.Usage{Input: 100, Output: 3}, nil })
		if err != nil || e.find(job.ID).Cost <= 0 {
			t.Fatal("missing settled generation", err)
		}
		check(t, e, job.ID, callSnapshot(t, e), "running", "")
	})
}
