package pilot

import (
	"context"
	"errors"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

// Model a policy edit while the PR is being prepared. Once a receipt
// exists, the worker must leave it sealed even if the write is refused.
func TestIssuePublicationWriteBoundaries(t *testing.T) {
	for _, kind := range []string{"new", "repair"} {
		for _, when := range []string{"during-ref-check", "before-checkpoint", "after-checkpoint"} {
			t.Run(kind+"/"+when, func(t *testing.T) {
				e, r := liveHarness(t)
				task := e.db.Tasks[0]
				if kind == "repair" {
					e.db.Bindings[task.ID] = PullIdentity{17, 123}
					task.Number, task.Head, task.PR = 9, strings.Repeat("b", 40), "https://github.com/demo/checkout/pull/9"
					task.Feedback = "failed: CI"
					r.status = taskSignal(task, "failed", "CI")
					r.status.BaseSHA = strings.Repeat("a", 40)
				}
				// Use full Git object identities so both durable checkpoints
				// go through the same validation as the production client.
				e.forge = &scriptedPublisher{recorder: r}
				applyPolicy(t, e, `{"require_approval":true}`)
				if !e.step(t.Context()) || task.Status != "awaiting_approval" || e.Decide(task.ID, task.ApprovalID, "approve", "") != nil {
					t.Fatal("missing approval", task.Status, task.Error)
				}
				charge, calls := task.Cost, len(r.requested)
				ctx, job := callJob(t, e)
				id := job.ID
				pub := e.db.Pending[id]
				ref, sealed := publicationStages(pub)
				if err := e.stage(ctx, id, "publishing", "准备写入分支", nil, ""); err != nil {
					t.Fatal(err)
				}
				if err := e.savePublication(ctx, job, e.db.Proofs[id], ref); err != nil {
					t.Fatal(err)
				}
				reader := &checkedIssues{Forge: r}
				e.forge = reader
				disable := func() { applyPolicy(t, e, `{"scanners":["ci"]}`) }
				if when == "during-ref-check" {
					reader.before = func(_ int, _ *forge.Issue) error { disable(); return nil }
				}
				check := func(stage forge.PublicationProof, op forge.PublicationWrite, want error) {
					t.Helper()
					if err := e.guardIssueWrite(ctx, job, stage, op); !errors.Is(err, want) {
						t.Fatalf("%s: %v, want %v", op, err, want)
					}
				}
				check(ref, forge.BeforePullWrite, forge.ErrPublicationConflict)
				check(sealed, forge.BeforeRefWrite, forge.ErrPublicationConflict)
				check(ref, "invalid", forge.ErrPublicationConflict)
				final := ref
				wantReads := int32(2)
				if when == "during-ref-check" {
					wantReads = 1
					check(ref, forge.BeforeRefWrite, errIssuePolicy)
				} else {
					check(ref, forge.BeforeRefWrite, nil)
					check(ref, forge.BeforePullCheckpoint, nil)
					if when == "before-checkpoint" {
						disable()
						if err := e.savePublication(ctx, job, ref, sealed); !errors.Is(err, errIssuePolicy) {
							t.Fatal("sealed an unapproved request", err)
						}
					} else {
						if err := e.savePublication(ctx, job, ref, sealed); err != nil {
							t.Fatal(err)
						}
						final = sealed
						check(sealed, forge.BeforePullWrite, nil)
						stopped, cancel := context.WithCancel(ctx)
						cancel()
						if err := e.guardIssueWrite(stopped, job, sealed, forge.BeforePullWrite); !errors.Is(err, context.Canceled) {
							t.Fatal(err)
						}
						disable()
						check(sealed, forge.BeforePullWrite, errIssuePolicy)
					}
				}
				publicationSnapshot(t, e, id, final)
				if reader.count.Load() != wantReads || task.Cost != charge || len(r.requested) != calls || task.ApprovalID != "" ||
					task.JournalDigest != final.Digest || e.db.Proofs[id] != final {
					t.Fatal("unexpected charges, reads or checkpoint")
				}
			})
		}
	}
}
