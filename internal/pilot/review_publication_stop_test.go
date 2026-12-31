package pilot

import (
	"context"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func TestStopAfterSuccessfulReview(t *testing.T) {
	for _, kind := range []string{"shutdown", "worker", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"repair":{"enabled":true,"model":"repair"},"specialists":[
				{"name":"QA","enabled":true,"stage":"review","parallel":true},
				{"name":"API","enabled":true,"stage":"review","parallel":true,"depends_on":["审查","QA"]},
				{"name":"Followup","enabled":true,"stage":"review","when":"repair"}]}}`)
			parent, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			sub, job, ok := e.claim(parent)
			if !ok {
				t.Fatal("missing initial claim")
			}
			worker, stop := context.WithCancel(sub)
			defer stop()
			// Four checks authorize the writer and three reviewers. The
			// fifth runs after both review waves and before a journal exists.
			reader := &checkedIssues{Forge: f, before: func(n int, _ *forge.Issue) error {
				if n == 5 {
					switch kind {
					case "shutdown":
						shutdown()
					case "worker":
						stop()
					case "cancel":
						return e.Action(job.ID, "cancel")
					}
				}
				return nil
			}}
			e.forge = reader
			e.work(parent, worker, job)
			task := e.find(job.ID)
			if reader.count.Load() != 5 || len(task.Calls) != 4 || task.Calls[3].Name != "API" ||
				task.Cost <= 0 || task.Cost != e.db.Spent || len(f.publications) != 0 {
				t.Fatal("wrong stop point", task.Status, reader.count.Load(), len(task.Calls))
			}
			for _, c := range task.Calls {
				if c.Status != "ok" || c.ReviewRejected {
					t.Fatal("expected a completed generation")
				}
			}
			noIssueWork(t, e, task)
			x, next := bootCallSnapshot(t, e, callSnapshot(t, e))
			got := x.find(job.ID)
			got.Next = time.Time{}
			if x.step(t.Context()) || len(next.requested) != 0 || len(next.publications) != 0 ||
				got.Cost != task.Cost || x.db.Spent != e.db.Spent || len(got.Calls) != 4 {
				t.Fatalf("unexpected dispatch from %s, %d extra calls, cost increased=%t, publications=%d",
					task.Status, len(got.Calls)-4, got.Cost > task.Cost, len(next.publications))
			}
			if kind == "cancel" {
				if got.Status != "cancelled" {
					t.Fatal("lost operator cancellation", got.Status)
				}
				return
			}
			if got.Status != "failed" || !strings.Contains(got.Error, "手动重试") || x.db.History[job.ID][0].Failure == "审查未通过" {
				t.Fatal("missing manual stop", got.Status)
			}
			if err := x.Action(job.ID, "retry"); err != nil || !x.step(t.Context()) ||
				len(next.requested) != 1 || len(next.publications) != 1 {
				t.Fatal("explicit retry failed", err)
			}
		})
	}
}

func TestShutdownAtApprovalWaveBoundary(t *testing.T) {
	for _, phase := range []string{"last", "more"} {
		t.Run(phase, func(t *testing.T) {
			e, f := liveHarness(t)
			if phase == "more" {
				applyPolicy(t, e, `{"agents":{"specialists":[{"name":"QA","enabled":true,"stage":"review","parallel":true,"depends_on":["审查"]}]}}`)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.models = stopAfterVerdict{recorder: f, cancel: cancel}
			if !e.step(ctx) {
				t.Fatal("no initial dispatch")
			}
			job := e.db.Tasks[0]
			noIssueWork(t, e, job)
			want := "failed"
			if phase == "more" {
				want = "queued"
			}
			if job.Status != want || len(job.Calls) != 2 || job.Calls[1].Status != "ok" ||
				bool(job.Calls[1].ReviewRejected) || job.Cost <= 0 || job.Cost != e.db.Spent || len(f.publications) != 0 {
				t.Fatal("wrong recovery after review approval", job.Status, len(job.Calls))
			}
		})
	}
}

func TestShutdownAfterPublicationJournal(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[{"name":"QA","enabled":true,"stage":"review","parallel":true}]}}`)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	e.forge = &scriptedPublisher{recorder: f, publish: func(forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error) {
		stop()
		return forge.Pull{}, context.Canceled
	}}
	if !e.step(ctx) || e.Pause(true) != nil {
		t.Fatal("could not stop after the journal write")
	}
	job := e.db.Tasks[0]
	if job.Status != "queued" || len(job.Calls) != 3 || job.JournalDigest == "" || e.db.Proofs[job.ID].Stage != "ready" {
		t.Fatal("lost replayable publication", job.Status)
	}
	x, next := bootCallSnapshot(t, e, callSnapshot(t, e))
	got := x.find(job.ID)
	got.Next = time.Time{}
	if x.step(t.Context()) || x.Pause(false) != nil || !x.step(t.Context()) || got.Status != "pr_open" ||
		len(next.publications) != 1 || digest(next.publications[0]) != job.JournalDigest || len(next.requested) != 0 ||
		len(got.Calls) != len(job.Calls) || got.Cost != job.Cost || x.db.Spent != e.db.Spent {
		t.Fatal("pause or replay changed the reviewed patch or repeated model work")
	}
}
