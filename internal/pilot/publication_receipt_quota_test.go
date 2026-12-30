package pilot

import (
	"errors"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// Lose the response after sealing a create request. Restart on a new UTC
// day: the task has a journal and a receipt, but no local PR number yet.
func lostCreateReceipt(t *testing.T) (*Engine, *recorder, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"daily_prs":1}`)
	job := e.db.Tasks[0]
	e.forge = &scriptedPublisher{recorder: f, publish: func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
		ref, receipt := publicationStages(p)
		if q != (forge.PublicationProof{}) || save(ref) != nil || save(receipt) != nil {
			t.Fatal("could not checkpoint creation")
		}
		return forge.Pull{}, errors.New("lost response")
	}}
	if !e.step(t.Context()) || job.Status != "queued" || e.db.Proofs[job.ID].Stage != "create" || !job.ReservedPR || e.db.PRs != 1 {
		t.Fatal("missing charged creation")
	}
	e.db.Day, job.Next = "2000-01-01", time.Time{}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	x := reopenPublication(t, e, f, f)
	job = x.find(job.ID)
	if x.db.PRs != 0 || job.ReservedPR || job.Number != 0 || x.db.Proofs[job.ID] != e.db.Proofs[job.ID] {
		t.Fatal("lost proof or stale reservation after restart")
	}
	return x, f, job
}

func TestPublicationQuotaCreateReceipt(t *testing.T) {
	for _, scenario := range []string{"available", "full", "race", "conflict"} {
		t.Run(scenario, func(t *testing.T) {
			e, f, job := lostCreateReceipt(t)
			id, ctx := job.ID, t.Context()
			proof, paid := e.db.Proofs[id], digest(job.Calls)
			var finish func()
			if scenario == "race" {
				sub, claimed := callJob(t, e)
				finish = func() { e.work(ctx, sub, claimed) }
			}
			if scenario != "available" {
				// A different, disjoint task consumes today's only slot,
				// either before admission or after claim but before replay.
				if finish == nil && e.Action(id, "pause") != nil {
					t.Fatal("pause")
				}
				quotaIndependentPatch(t, e, f)
				if e.Create(job.Repo, "independent change", "") != nil || !e.step(ctx) || e.db.PRs != 1 || len(f.publications) != 1 {
					t.Fatal("other publication")
				}
				if finish == nil && e.Action(id, "resume") != nil {
					t.Fatal("resume")
				}
			}
			before, spent, requests := e.db.PRs, e.db.Spent, len(f.requested)
			reads := 0
			e.forge = &scriptedPublisher{recorder: f, publish: func(p forge.Publication, q forge.PublicationProof, _ func(forge.PublicationProof) error) (forge.Pull, error) {
				if q != proof || q.Validate(p) != nil {
					t.Fatal("expected read-only create receipt")
				}
				reads++
				if scenario == "conflict" {
					return forge.Pull{}, forge.ErrPublicationConflict
				}
				return forge.Pull{RepoID: 17, PRID: 124, Number: 10, URL: "https://github.com/demo/checkout/pull/10", HeadSHA: q.HeadSHA}, nil
			}}
			if finish != nil {
				finish()
			} else {
				requireQueueDetail(t, e, job, "ready")
				if !e.step(ctx) {
					t.Fatal("receipt blocked by quota")
				}
			}
			if scenario == "conflict" {
				if job.Status != "failed" || job.Number != 0 || e.db.Proofs[id] != proof || e.Action(id, "retry") != nil || !e.step(ctx) || job.Status != "failed" || reads != 2 || e.db.Proofs[id] != proof {
					t.Fatal("conflict lost evidence or prevented a read-only retry")
				}
			} else if job.Status != "pr_open" || job.Number != 10 || job.Head != proof.HeadSHA || len(e.db.Pending)+len(e.db.Proofs) != 0 || reads != 1 {
				t.Fatal("receipt not reconciled", job.Status, job.Error)
			}
			if e.db.PRs != before || job.ReservedPR || e.db.Spent != spent || digest(job.Calls) != paid || len(f.requested) != requests {
				t.Fatal("read-only replay repeated a charge or model request")
			}
			callSnapshot(t, e)
		})
	}
}

func TestPublicationQuotaCreateReceiptExclusions(t *testing.T) {
	for _, change := range []string{"ready", "ref", "missing proof", "missing journal", "marker", "digest", "body", "branch", "binding", "approval"} {
		t.Run(change, func(t *testing.T) {
			e, _, job := lostCreateReceipt(t)
			id := job.ID
			p, q := e.db.Pending[id], e.db.Proofs[id]
			switch change {
			case "ready":
				e.readyPublication(job)
			case "ref":
				e.db.Proofs[id], _ = publicationStages(p)
			case "missing proof":
				delete(e.db.Proofs, id)
			case "missing journal":
				delete(e.db.Pending, id)
			case "marker":
				q.Marker = ""
				e.db.Proofs[id] = q
			case "digest":
				job.JournalDigest = ""
			case "body":
				p.Body += " changed"
				e.db.Pending[id] = p
			case "branch":
				job.Branch += "other"
			case "binding":
				e.db.Bindings[id] = PullIdentity{17, 123}
			case "approval":
				job.ApprovalID = "unapproved"
			}
			e.db.PRs = e.cfg.PRs
			if _, _, ok := e.claim(t.Context()); ok || !e.newPRLimitReached(job) {
				t.Fatal("unsafe release of quota gate")
			}
		})
	}
}
