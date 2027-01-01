package pilot

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A completed, metered run can still lack a patch verdict. A diagnostic
// must never switch a first-only reviewer to its repair-only counterpart.
func TestInvalidReviewPreservesPhase(t *testing.T) {
	for _, phase := range []string{"first", "repair"} {
		for _, parallel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/parallel=%t", phase, parallel), func(t *testing.T) {
				f, open := sdkReviewHarness(t, parallel)
				e := open()
				job := e.db.Tasks[0]
				if phase == "repair" {
					job.Feedback = "Keep existing clients working"
				}
				feedback := job.Feedback
				qa := "qa-" + phase
				f.reject, f.code = qa, 200
				f.body = `{"status":"completed","usage":{"input_tokens":20,"output_tokens":8},"output":"{\"feedback\":\"private-unconfirmed\"}"}`
				if !e.step(t.Context()) || job.Status != "failed" || job.ReviewStop != reviewService ||
					!strings.Contains(job.Error, agent.ErrInvalidReview.Error()) || job.Feedback != feedback ||
					len(job.Calls) != 3 || len(e.db.Inflight)+len(e.db.Pending)+len(e.db.ReviewCandidates)+len(f.repo.publications) != 0 {
					t.Fatal(job.Status, job.Error, job.Feedback, f.calls)
				}
				for _, c := range job.Calls {
					if (c.Status == "failed") != (c.Model == qa) || c.Estimated || bool(c.ReviewRejected) ||
						c.Usage.Input != 20 || c.Usage.Output != 8 {
						t.Fatal("invalid call classification", c)
					}
				}
				if u := e.ProviderOverview().Providers[0].Usage; u.Calls != 3 || u.Errors != 1 || u.Estimated != 0 {
					t.Fatal("incorrect retained usage", u)
				}
				checkSDKReviewClassification(t, e, job)
				checkCallSpend(t, .000120, job.Cost, e.db.Spent)
				checkCallSpend(t, 0, e.reserved)
				if bytes.Contains(callSnapshot(t, e), []byte("private-unconfirmed")) || e.step(t.Context()) {
					t.Fatal("retained invalid feedback or retried a paid request")
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				f.reject = ""
				e = open()
				job = e.find(job.ID)
				if e.step(t.Context()) || job.Status != "failed" || job.Feedback != feedback || len(f.calls) != 3 {
					t.Fatal("restart repeated the paid review or changed phase")
				}
				if err := e.Action(job.ID, "retry"); err != nil || job.Feedback != feedback || !e.step(t.Context()) ||
					job.Status != "pr_open" || len(f.repo.publications) != 1 || len(f.calls) != 6 {
					t.Fatal("manual retry did not complete the original phase", err, f.calls)
				}
				for _, wave := range [][]string{f.calls[:3], f.calls[3:]} {
					if wave[0] != "writer" || !slices.Contains(wave, qa) || !slices.Contains(wave, "reviewer") {
						t.Fatal("omitted a required reviewer", f.calls)
					}
				}
				checkCallSpend(t, .000240, job.Cost, e.db.Spent)
				callSnapshot(t, e)
			})
		}
	}
}

func TestInvalidReviewCrashAfterSettlement(t *testing.T) {
	e, repo, m := startReview(t, reviewPolicy)
	m.unavailable, m.bad = false, "format"
	ctx, job := callJob(t, e)
	if err := e.execute(ctx, job, &result{}); !errors.Is(err, agent.ErrInvalidReview) {
		t.Fatal(err)
	}
	// Simulate exit after the direct client has returned {} and settlement
	// has removed its intent, but before work can record the terminal state.
	raw := callSnapshot(t, e)
	if err := CheckReviewStop("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, raw)
	x.models, x.forge = e.models, repo
	task := x.find(job.ID)
	if x.step(t.Context()) || task.Status != "failed" || task.ReviewStop != reviewService ||
		task.Feedback != "" || len(repo.publications) != 0 || len(m.calls) != 4 {
		t.Fatal("replayed a review without an operator decision", task.Status, m.calls)
	}
	checkCallSpend(t, .0004, task.Cost, x.db.Spent)
	m.bad = ""
	if err := x.Action(job.ID, "retry"); err != nil || !x.step(t.Context()) || task.Status != "pr_open" ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "QA", "plan", "code", "review", "QA"}) {
		t.Fatal("manual retry changed the first review group", err, m.calls)
	}
	checkCallSpend(t, .0008, task.Cost, x.db.Spent)
	callSnapshot(t, x)
}

func TestInvalidReviewConsumesOneShot(t *testing.T) {
	e, repo, m := failedReview(t)
	task := e.db.Tasks[0]
	q := reviewQuote(t, e)
	enqueueReview(t, e)
	m.unavailable, m.bad = false, "format"
	if !e.step(t.Context()) || task.Status != "failed" || task.ReviewStop != reviewService || task.Feedback != "" ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "fallback", "review", "QA"}) ||
		len(e.db.ReviewCandidates)+len(e.db.Pending)+len(repo.publications) != 0 || e.step(t.Context()) ||
		e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{q.Revision, true}) == nil {
		t.Fatal("invalid result renewed review consent or authorized coding", task.Status, m.calls)
	}
	checkCallSpend(t, .0004, task.Cost, e.db.Spent)
	m.bad = ""
	if err := e.Action(task.ID, "retry"); err != nil || !e.step(t.Context()) || task.Status != "pr_open" ||
		!slices.Equal(m.calls[6:], []string{"plan", "code", "review", "QA"}) || len(repo.publications) != 1 {
		t.Fatal("full retry skipped the first reviewer", err, m.calls)
	}
	callSnapshot(t, e)
}

func TestInvalidReviewAndExplicitRefusal(t *testing.T) {
	for _, invalid := range []bool{true, false} {
		f, open := sdkReviewHarness(t, true)
		e := open()
		task := e.db.Tasks[0]
		f.refuse = "reviewer"
		if invalid {
			f.reject, f.code = "qa-first", 200
			f.body = `{"status":"completed","usage":{"input_tokens":20,"output_tokens":8},"output":"{\"approved\":false,\"feedback\":\"\"}"}`
		}
		if !e.step(t.Context()) || !strings.Contains(task.Feedback, "Keep the old API") || len(f.repo.publications) != 0 {
			t.Fatal("lost real rejection", task.Status, task.Feedback)
		}
		for _, c := range task.Calls {
			if bool(c.ReviewRejected) != (c.Model == "reviewer") {
				t.Fatal("invalid reply became a veto", c)
			}
		}
		if invalid && (task.Status != "failed" || e.step(t.Context())) {
			t.Fatal("automatic retry with a missing verdict")
		}
		if !invalid {
			task.Next = time.Time{}
			f.refuse = ""
			if task.Status != "queued" || !e.step(t.Context()) || task.Status != "pr_open" || !slices.Contains(f.calls[3:], "qa-repair") {
				t.Fatal("valid rejection did not produce an ordinary repair", task.Status, f.calls)
			}
		}
		callSnapshot(t, e)
	}
}
