package pilot

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A correction can pass the patch gate and replace Files before the worker
// is cancelled or the test fails. Only the original PR was ever published.
func TestGoalUnpublishedCorrection(t *testing.T) {
	for _, scenario := range []string{"cancel/merged", "cancel/closed", "retry/merged", "retry/closed", "retry/open"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			e, f, parent, child := contextGoal(t)
			if !e.step(ctx) || parent.Status != "pr_open" {
				t.Fatal("original PR")
			}
			f.status = taskSignal(parent, "failed", "CI failure")
			if err := e.SyncPRs(ctx, parent.ID); err != nil || parent.Status != "queued" {
				t.Fatal("correction not queued", err)
			}
			action, state, _ := strings.Cut(scenario, "/")
			const extra = "src/unsent.go"
			const marker = "unpublished-only"
			parent.Next = time.Time{}
			e.models = alternateWriter{f, extra, marker}
			test := e.test
			e.test = func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
				if files[extra] != marker {
					t.Fatal("expected the replacement draft")
				}
				if action == "cancel" {
					if err := e.Action(parent.ID, "cancel"); err != nil {
						t.Fatal(err)
					}
				}
				return extra + ": " + marker, agent.ErrTestFailed
			}
			if !e.step(ctx) || len(f.publications) != 1 || !strings.Contains(parent.Diff, marker) ||
				!slices.Equal(parent.PathInfo.Published, []string{"src/y"}) || e.dependenciesMet(child) {
				t.Fatal("unexpected correction", parent.Status, parent.Error)
			}
			e.models, e.test = f, test
			paid := digest([]any{parent.Cost, parent.Calls, e.db.Bindings[parent.ID]})
			f.status = taskSignal(parent, state, "")
			// Until the PR observation succeeds, ordinary path guards must
			// still reject the draft. Never assume the discarded path early.
			e.cfg.Repos[0].ExcludePaths = []string{extra}
			parent.Next = time.Time{}
			if !e.GoalBoard().Goals[0].Disabled || e.step(ctx) || action == "cancel" &&
				(e.SyncPRs(ctx, parent.ID) == nil || !errors.Is(e.Action(parent.ID, "retry"), errTaskPathScope)) {
				t.Fatal("unresolved draft escaped its scope")
			}
			e.cfg.Repos[0].ExcludePaths = nil
			if action == "cancel" {
				if parent.Status != "cancelled" || e.Action(parent.ID, "archive") != nil || e.SyncPRs(ctx, parent.ID) != nil {
					t.Fatal("could not reconcile the archived cancellation")
				}
			} else {
				if parent.Status != "queued" || !e.step(ctx) {
					t.Fatal("could not recheck the retry")
				}
			}
			want := state
			if state == "open" {
				want = "pr_open"
			}
			if parent.Status != want || parent.Diff != "" || parent.Error != "" || parent.Feedback != "" ||
				!parent.Next.IsZero() || !slices.Equal(parent.Files, parent.PathInfo.Published) || parent.Summary == "independent update" {
				t.Errorf("unpublished repair remained on %s, files %v", parent.Status, parent.Files)
			}
			if paid != digest([]any{parent.Cost, parent.Calls, e.db.Bindings[parent.ID]}) ||
				len(f.publications) != 1 || len(f.requested) != 1 || e.dependenciesMet(child) != (state == "merged") {
				t.Fatal("observation changed billing, PR or dependency")
			}
			if h := e.db.History[parent.ID]; len(h) < 2 || !strings.Contains(h[1].Diff, marker) {
				t.Fatal("original attempt was destroyed")
			}

			// Narrow the deployment to exclude only the discarded proposal.
			e.defaults.Repos[0].ExcludePaths = []string{extra}
			x := reopenPublication(t, e, f, f)
			board := x.GoalBoard().Goals[0]
			if board.Disabled || (board.Completed == 1) != (state == "merged") ||
				(board.Blocked == 2) != (state == "closed") || (board.Waiting == 1) != (state == "open") {
				t.Fatal("discarded path disabled progress", board)
			}
			if rows, ok := x.AttemptViews(parent.ID); !ok || len(rows) != len(x.db.History[parent.ID])-1 {
				t.Fatal("wrong visible history after scope change")
			} else {
				requirePrivate(t, rows, extra, marker)
			}
			view, err := x.TaskDetail(AdminEntry(), parent.ID, "")
			if err != nil || bytes.Contains(view.Body, []byte(extra)) || bytes.Contains(view.Body, []byte(marker)) ||
				readLogs(t, x, AdminEntry(), LogQuery{Task: parent.ID, Q: marker}).Total != 0 {
				t.Fatal("excluded repair exposed through the current task or its logs")
			}
			if state == "merged" && action == "retry" {
				// Attempt cards have an independent global retention limit.
				// Losing that provenance must not make the raw event searchable.
				delete(x.db.History, parent.ID)
				x.invalidateView()
				full, err := x.View()
				if err != nil || bytes.Contains(full, []byte(extra)) || bytes.Contains(full, []byte(marker)) ||
					readLogs(t, x, AdminEntry(), LogQuery{Task: parent.ID, Q: marker}).Total != 0 {
					t.Fatal("trimmed attempt history exposed a private repair")
				}
			}
			if x.step(ctx) != (state == "merged") || (x.find(child.ID).Attempt > 0) != (state == "merged") {
				t.Fatal("only a verified merge should release the next step")
			}
			if state == "open" {
				// New feedback may start another repair. It must not inherit
				// the rejected content, even through Previous attempt.
				job := x.find(parent.ID)
				f.status = taskSignal(job, "changes_requested", "fresh review")
				if err := x.SyncPRs(ctx, job.ID); err != nil || job.Status != "failed" || x.Action(job.ID, "retry") != nil {
					t.Fatal("new feedback not admitted", err)
				}
				if !x.step(ctx) || len(f.requested) != 2 {
					t.Fatal("new repair did not run", job.Status, job.Error)
				}
				if f.requested[1].Feedback == "" || strings.Contains(f.requested[1].Feedback, "Previous attempt") {
					t.Fatal("repair reused the earlier policy's context")
				}
				requirePrivate(t, f.requested[1], extra, marker)
				if logs := readLogs(t, x, AdminEntry(), LogQuery{Task: parent.ID, Q: marker}); logs.Total != 0 {
					t.Fatal("new dispatch exposed older excluded test output")
				}
				history := x.db.History[parent.ID]
				x.db.History[parent.ID] = history[len(history)-1:]
				x.invalidateView()
				if logs := readLogs(t, x, AdminEntry(), LogQuery{Task: parent.ID, Q: marker}); logs.Total != 0 {
					t.Fatal("trimmed attempt log escaped after new publication replaced the scope hash")
				}
				if logs := readLogs(t, x, AdminEntry(), LogQuery{Task: parent.ID, Kind: "log"}); logs.Total == 0 {
					t.Fatal("newer verified events were lost with the old log prefix")
				}
			}
		})
	}
}

func TestRepairObservationPreservesDiscoveryOrigin(t *testing.T) {
	for _, mode := range []string{"original", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			e, f := liveHarness(t)
			const origin = "src/original.go"
			if e.Action(e.db.Tasks[0].ID, "cancel") != nil ||
				e.enqueue(candidate{repo: "demo/checkout", source: "todo", key: origin, title: "update", files: []string{origin}}) != nil ||
				!e.step(ctx) {
				t.Fatal("could not publish scan task")
			}
			job := e.db.Tasks[0]
			if mode == "legacy" {
				job.PathInfo.Origin = nil // older volumes recorded only the proposal
			}
			prior := slices.Clone(job.PathInfo.Origin)
			f.status = taskSignal(job, "failed", "fix")
			if err := e.SyncPRs(ctx, job.ID); err != nil || job.Status != "queued" {
				t.Fatal("no pending correction", err)
			}
			job.Next = time.Time{}
			f.status = taskSignal(job, "open", "")
			if !e.step(ctx) || job.Status != "pr_open" || job.Diff != "" || !slices.Equal(job.Files, []string{"src/y"}) {
				t.Fatal("not tracking original PR")
			}
			e.cfg.Repos[0].ExcludePaths = []string{origin}
			f.status = taskSignal(job, "changes_requested", "new feedback")
			if err := e.SyncPRs(ctx, job.ID); err != nil || job.Status != "failed" ||
				!errors.Is(e.Action(job.ID, "retry"), errTaskPathScope) || e.step(ctx) || len(f.requested) != 1 {
				t.Fatal("missing or excluded discovery origin admitted a repair", err)
			}
			e.cfg.Repos[0].ExcludePaths = nil
			if e.Action(job.ID, "retry") != nil || !e.step(ctx) || job.Status != "pr_open" ||
				len(f.requested) != 2 || !slices.Equal(job.PathInfo.Origin, prior) {
				t.Fatal("correction replaced discovery origin with proposal files")
			}
		})
	}
}
