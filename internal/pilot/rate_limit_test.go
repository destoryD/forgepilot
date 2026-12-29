package pilot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

type limitedForge struct {
	*recorder
	active, onStatus, onSnapshot, afterSnapshot, onIssues, onPublish error
	reads                                                            int
}

func (f *limitedForge) RateLimit() error { return f.active }
func (f *limitedForge) Status(ctx context.Context, repo string, number int) (forge.Status, error) {
	f.reads++
	if f.onStatus != nil {
		return forge.Status{}, f.onStatus
	}
	return f.recorder.Status(ctx, repo, number)
}
func (f *limitedForge) Snapshot(ctx context.Context, repo, branch string) (forge.Snapshot, error) {
	f.reads++
	if f.onSnapshot != nil {
		return forge.Snapshot{}, f.onSnapshot
	}
	f.active = f.afterSnapshot
	return f.recorder.Snapshot(ctx, repo, branch)
}
func (f *limitedForge) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	f.reads++
	if f.onIssues != nil {
		return nil, f.onIssues
	}
	return f.recorder.Issues(ctx, repo, label)
}
func (f *limitedForge) PublishTracked(ctx context.Context, p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
	if f.onPublish != nil {
		return forge.Pull{}, f.onPublish
	}
	return f.recorder.PublishTracked(ctx, p, q, save)
}

func TestRateLimitStopsSyncBatch(t *testing.T) {
	e, f := liveHarness(t)
	ctx := t.Context()
	if !e.step(ctx) || e.Create("demo/checkout", "another issue", "") != nil || !e.step(ctx) || len(f.publications) != 1 {
		t.Fatal("setup")
	}
	approveTestOverlap(t, e, e.db.Tasks[0])
	if !e.step(ctx) || len(f.publications) != 2 {
		t.Fatal("two published tasks required")
	}
	until := now().Add(time.Minute)
	gh := &limitedForge{recorder: f, onStatus: fmt.Errorf("private header: %w", &forge.RateLimitError{RetryAt: until})}
	e.forge = gh
	err := e.SyncPRs(ctx, "")
	if !errors.Is(err, forge.ErrRateLimited) || githubRetryAt(err) != until || strings.Contains(err.Error(), "private") || gh.reads != 1 {
		t.Fatalf("expected one read and sanitized cooldown, got %d and %v", gh.reads, err)
	}
	gh.active = gh.onStatus
	if err := e.SyncPRs(ctx, ""); githubRetryAt(err) != until || gh.reads != 1 {
		t.Fatal("queried during cooldown", err)
	}
	gh.active = nil
	gh.onStatus = errors.New("forbidden")
	if err := e.SyncPRs(ctx, ""); err == nil || errors.Is(err, forge.ErrRateLimited) || gh.reads != 3 {
		t.Fatal("permission failure stopped batch", err)
	}
}

func TestRateLimitStopsAllScanners(t *testing.T) {
	e, f := liveHarness(t)
	e.cfg.Scanners = []string{"issue", "ci", "todo"}
	r := e.cfg.Repos[0]
	r.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, r)
	until := now().Add(time.Minute)
	limit := fmt.Errorf("private adapter detail: %w", &forge.RateLimitError{RetryAt: until})
	gh := &limitedForge{recorder: f, onIssues: limit}
	e.forge = gh
	for _, preexisting := range []bool{false, true} {
		if preexisting {
			gh.active = limit
		}
		n, err := e.Scan(t.Context(), "")
		if n != 0 || gh.reads != 1 || githubRetryAt(err) != until || strings.Contains(err.Error(), "private") || strings.Contains(e.db.Scan, "private") || len(e.db.Tasks) != 1 {
			t.Fatal("did not stop rate-limited scan", n, gh.reads, err, e.db.Scan)
		}
	}
}

func TestRateLimitDefersWebhookWithoutSpendingRetry(t *testing.T) {
	for _, kind := range []string{"pr", "issue", "active"} {
		t.Run(kind, func(t *testing.T) {
			e, f := liveHarness(t)
			ctx := t.Context()
			if !e.step(ctx) {
				t.Fatal("setup")
			}
			e.EnableWebhooks()
			until := now().Add(4 * time.Minute)
			limit := fmt.Errorf("wrapped: %w", &forge.RateLimitError{RetryAt: until})
			gh := &limitedForge{recorder: f, onIssues: limit, onStatus: limit}
			e.forge = gh
			s := webhook(1, "issue")
			if kind == "pr" {
				s.Kind = "pr"
				s.Number = 9
				f.status = taskSignal(e.db.Tasks[0], "open", "")
			}
			if kind == "active" {
				gh.active = limit
			}
			sendSignal(t, e, s)
			e.db.Webhooks[0].Attempts = maxWebhookAttempts - 1
			e.webhookStep(ctx)
			e.webhookStep(ctx)
			x := reopenPublication(t, e, f, f)
			x.EnableWebhooks()
			x.webhookStep(ctx)
			d := x.db.Webhooks[0]
			if d.Status != "pending" || !d.Next.Equal(until) || d.Attempts != maxWebhookAttempts-1 || (gh.reads == 0) != (kind == "active") || gh.reads > 1 {
				t.Fatalf("delivery consumed or lost: %+v reads=%d", d, gh.reads)
			}
			x.db.Webhooks[0].Next = time.Time{}
			x.webhookStep(ctx)
			if x.db.Webhooks[0].Status != "ok" || x.db.Webhooks[0].Attempts != maxWebhookAttempts {
				t.Fatalf("not resumed: %+v", x.db.Webhooks)
			}
		})
	}
}

func TestRateLimitUnpaidPreflight(t *testing.T) {
	for _, step := range []string{"claim", "snapshot", "before-model", "repair", "manual-repair"} {
		t.Run(step, func(t *testing.T) {
			var e *Engine
			var f *recorder
			if strings.Contains(step, "repair") {
				e, f, _ = queuedCorrection(t)
			} else {
				e, f = liveHarness(t)
			}
			task := e.db.Tasks[0]
			until := now().Add(2 * time.Minute)
			limit := &forge.RateLimitError{RetryAt: until}
			gh := &limitedForge{recorder: f}
			e.forge = gh
			switch step {
			case "claim":
				gh.active = limit
			case "snapshot":
				gh.onSnapshot = limit
			case "before-model":
				gh.afterSnapshot = limit
			case "manual-repair":
				if e.Action(task.ID, "cancel") != nil || e.Action(task.ID, "retry") != nil || !task.ManualRepair {
					t.Fatal("manual retry")
				}
				fallthrough
			case "repair":
				gh.onStatus = limit
			}
			before := *task
			calls, writes := len(f.requested), len(f.publications)
			if claimed := e.step(t.Context()); claimed != (step != "claim") {
				t.Fatal("unexpected claim result")
			}
			if step == "claim" {
				if gh.reads != 0 || len(e.db.History[task.ID]) != 0 {
					t.Fatal("claimed during cooldown")
				}
			} else if !task.Next.Equal(until) {
				t.Fatal("missing retry deadline", task.Next)
			}
			if task.Status != "queued" || task.Attempt != before.Attempt || task.ManualRepair != before.ManualRepair || task.Feedback != before.Feedback ||
				len(f.requested) != calls || len(f.publications) != writes || task.Cost != before.Cost || e.reserved != 0 || len(e.db.Inflight)+len(e.db.Pending) != 0 {
				t.Fatalf("preflight consumed an attempt or changed feedback: %+v", task)
			}
			x := reopenPublication(t, e, f, f)
			job := x.find(task.ID)
			if step != "claim" && x.step(t.Context()) {
				t.Fatal("did not persist delay")
			}
			job.Next = time.Time{}
			if !x.step(t.Context()) || job.Status != "pr_open" || len(f.requested) != calls+1 {
				t.Fatal("not resumed", job.Status, job.Error)
			}
		})
	}
}

func TestRateLimitAfterPaymentKeepsPublicationJournal(t *testing.T) {
	e, f := liveHarness(t)
	until := now().Add(2 * time.Minute)
	e.forge = &limitedForge{recorder: f, onPublish: &forge.RateLimitError{RetryAt: until}}
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "queued" || task.Next != until || task.Attempt != 1 || task.Cost <= 0 ||
		task.JournalDigest == "" || e.db.Proofs[task.ID].Stage != "ready" || len(e.db.Pending) != 1 || e.db.PRs != 1 {
		t.Fatal("lost publication", task)
	}
	x := reopenPublication(t, e, f, f)
	job := x.find(task.ID)
	job.Next = time.Time{}
	if !x.step(t.Context()) || job.Status != "pr_open" || len(f.requested) != 1 || len(f.publications) != 1 || job.Cost != task.Cost || x.db.PRs != 1 {
		t.Fatal("replayed a paid call or lost publication receipt")
	}
}
