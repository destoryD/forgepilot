package pilot

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A repository read can fail before any model sees an Issue. It supplies
// neither a new code verdict nor a replacement for prior repair instructions.
func TestPrePatchSnapshotRetryPhase(t *testing.T) {
	const policy = `{"require_approval":true,"agents":{"specialists":[
		{"name":"Analyze","enabled":true,"stage":"plan","sources":["issue"],"when":"first"},
		{"name":"Issue QA","enabled":true,"stage":"review","sources":["issue"],"when":"first"},
		{"name":"Repair QA","enabled":true,"stage":"review","sources":["issue"],"when":"repair"}
	]}}`
	for _, prior := range []string{"first", "test", "review"} {
		for _, retry := range []string{"automatic", "restart", "manual-restart"} {
			t.Run(prior+"/"+retry, func(t *testing.T) {
				e, repo := liveHarness(t)
				applyPolicy(t, e, policy)
				e.models = &interleavedIssue{recorder: repo}
				job := e.db.Tasks[0]
				if prior != "first" {
					check := e.test
					if prior == "review" {
						repo.reject = true
					} else {
						e.test = func(context.Context, string, []string, map[string]string) (string, error) {
							return "preserve this assertion", agent.ErrTestFailed
						}
					}
					if !e.step(t.Context()) || job.Status != "queued" || job.Feedback == "" {
						t.Fatal("missing original repair request", job.Status, job.Error)
					}
					e.test, repo.reject, repo.requested = check, false, nil
					job.Next = time.Time{}
				}
				before, paid, calls := job.Feedback, job.Cost, len(job.Calls)
				status := "queued"
				if retry == "manual-restart" {
					job.Max = job.Attempt + 1
					status = "failed"
				}
				e.forge = unavailableRepairSnapshot{repo}
				if !e.step(t.Context()) || job.Status != status || len(job.Calls) != calls || len(repo.requested) != 0 ||
					len(e.db.Inflight)+len(e.db.Pending)+len(e.db.ReviewCandidates)+len(repo.publications) != 0 {
					t.Fatal("snapshot failure dispatched work or lost the retry", job.Status, job.Error)
				}
				history := e.db.History[job.ID]
				if len(history) == 0 {
					t.Fatal("missing snapshot attempt")
				}
				last := history[len(history)-1]
				raw, err := json.Marshal(history)
				if err != nil || strings.Contains(string(raw), "temporary repository error") {
					t.Fatal("invalid or unsanitized attempt history", err)
				}
				if last.Calls != 0 || last.Cost != 0 || last.Failure != "仓库与发布" {
					t.Fatal("inaccurate preflight history", last.Calls, last.Cost, last.Failure)
				}
				checkCallSpend(t, paid, job.Cost, e.db.Spent, e.db.RepoSpend[job.Repo])
				checkCallSpend(t, 0, e.reserved)
				if job.Feedback != before {
					t.Errorf("snapshot error changed feedback: got %q, want %q", job.Feedback, before)
				}
				switch retry {
				case "restart":
					e, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
				case "manual-restart":
					e = restartForReviewPhaseRetry(t, e, job)
				}
				job = e.find(job.ID)
				job.Next = time.Time{}
				model := &interleavedIssue{recorder: repo}
				e.forge, e.models = repo, model
				plan := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready"))
				if plan.Repair != (prior != "first") || plan.ReviewOnly || job.Feedback != before || job.Source != "issue" {
					t.Errorf("wrong retry phase: repair=%t feedback=%q", plan.Repair, job.Feedback)
				}
				want := agent.Task{Feedback: before}
				want.IncludePreviousAttempt(job.Diff)
				if !e.step(t.Context()) || job.Status != "awaiting_approval" || job.ApprovalID == "" ||
					len(e.db.Pending) != 1 || len(repo.publications) != 0 || len(repo.requested) != 1 {
					t.Fatal("retry skipped approval", job.Status, job.Error)
				}
				var roles []string
				for _, call := range job.Calls[calls:] {
					roles = append(roles, call.Name)
				}
				names := []string{"主 Agent", "审查", "Repair QA"}
				cost := .0002
				if prior == "first" {
					names = []string{"Analyze", "主 Agent", "审查", "Issue QA"}
					want.Advice, cost = "[Analyze] plan\n", .00021
				}
				got := repo.requested[0]
				if !slices.Equal(roles, names) || got.Feedback != want.Feedback || got.Advice != want.Advice || model.reviews.Load() != 2 {
					t.Fatal("unexpected retry roles or writer input", roles, got.Feedback, got.Advice)
				}
				checkCallSpend(t, paid+cost, job.Cost, e.db.Spent, e.db.RepoSpend[job.Repo])
				checkCallSpend(t, 0, e.reserved)
				callSnapshot(t, e)
			})
		}
	}
}
