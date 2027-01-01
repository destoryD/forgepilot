package pilot

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"forgepilot/internal/agent"
)

const approvalConflict = "Rebuild the change against the latest base branch to resolve the merge conflict."

func rejectedGoalCorrection(t *testing.T, note string) (*Engine, *recorder, *Task, *Task) {
	t.Helper()
	ctx := t.Context()
	e, f, parent, child := contextGoal(t)
	if !e.step(ctx) || parent.Status != "pr_open" {
		t.Fatal("original PR")
	}
	applyPolicy(t, e, `{"require_approval":true,"workflow":{"manual_conflict":true}}`)
	f.status = taskSignal(parent, "conflict", approvalConflict)
	f.status.Conflict = true
	if err := e.SyncPRs(ctx, parent.ID); err != nil || parent.Status != "failed" {
		t.Fatal("manual conflict", err, parent.Status)
	}
	if err := e.Action(parent.ID, "retry"); err != nil || !e.step(ctx) || parent.Status != "awaiting_approval" {
		t.Fatal("approval", err, parent.Status, parent.Error)
	}
	if err := e.Decide(parent.ID, parent.ApprovalID, "reject", note); err != nil {
		t.Fatal(err)
	}
	return e, f, parent, child
}

type correctionModel struct {
	*recorder
	reviews []string
}

func (m *correctionModel) Review(ctx context.Context, req agent.Task, p agent.Proposal) (agent.Review, error) {
	m.reviews = append(m.reviews, req.Feedback)
	return m.recorder.Review(ctx, req, p)
}

func TestApprovalFeedbackExistingPR(t *testing.T) {
	const tail = "注意不要覆盖订单号，必须补上跨币种用例"
	for _, tc := range []struct{ name, note string }{
		{"quote", "解决冲突：" + approvalConflict + "\n" + tail},
		{"Chinese", strings.Repeat("验", 1000-utf8.RuneCountInString(tail)) + tail},
		{"emoji", strings.Repeat("🟢", 1000-utf8.RuneCountInString(tail)) + tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, parent, child := rejectedGoalCorrection(t, tc.note)
			if tc.name == "emoji" {
				e.db.History = nil
				if err := e.save(); err != nil {
					t.Fatal(err)
				}
			}
			model := &correctionModel{recorder: f}
			x := reopenPublication(t, e, f, model)
			p := x.find(parent.ID)
			local := "人工退回 · " + tc.note
			if err := x.Action(parent.ID, "retry"); err != nil || p.Feedback != local {
				t.Fatal("requeued without note", err)
			}
			want := agent.Task{Feedback: "conflict: " + approvalConflict + "\n" + local}
			want.IncludePreviousAttempt(p.Diff)
			if !x.step(t.Context()) || p.Status != "awaiting_approval" || len(f.requested) != 3 || len(model.reviews) != 1 ||
				len(f.publications) != 1 || x.dependenciesMet(x.find(child.ID)) || p.Cost <= parent.Cost {
				t.Fatal("repair dispatch", p.Status, p.Error)
			}
			if f.requested[2].Feedback != want.Feedback || model.reviews[0] != want.Feedback || p.Feedback != local {
				t.Error("writer or reviewer lost the decision, or remote feedback persisted")
			}
		})
	}
}

func TestApprovalFeedbackPRPreflightRetry(t *testing.T) {
	note := strings.Repeat("<", 900) + "保留末尾要求"
	e, f, p, _ := rejectedGoalCorrection(t, note)
	applyPolicy(t, e, `{"agents":{"repair":{"enabled":true,"context_kib":8}}}`)
	f.status = taskSignal(p, "failed", strings.Repeat("a", 3600)+"old diagnostic")
	cost, calls := p.Cost, len(p.Calls)
	if err := e.Action(p.ID, "retry"); err != nil || !e.step(t.Context()) || p.Status != "failed" ||
		!strings.Contains(p.Error, "上下文限制") || p.Cost != cost || len(p.Calls) != calls || e.reserved != 0 || len(e.db.Inflight) != 0 {
		t.Fatal("oversized input reached a model", err, p.Status, p.Error)
	}
	x := reopenPublication(t, e, f, f)
	p = x.find(p.ID)
	if x.step(t.Context()) || p.Cost != cost || len(f.requested) != 2 {
		t.Fatal("preflight failure auto-retried")
	}
	applyPolicy(t, x, `{"agents":{"repair":{"enabled":true,"context_kib":64}}}`)
	f.status = taskSignal(p, "changes_requested", "latest diagnostic")
	want := agent.Task{Feedback: "changes_requested: latest diagnostic\n人工退回 · " + note}
	want.IncludePreviousAttempt(p.Diff)
	if err := x.Action(p.ID, "retry"); err != nil || !x.step(t.Context()) || p.Status != "awaiting_approval" ||
		len(f.requested) != 3 || f.requested[2].Feedback != want.Feedback || len(f.publications) != 1 {
		t.Fatal("stale diagnostic or lost decision after preflight", err, p.Status, p.Error)
	}
}

func TestApprovalFeedbackPRNewFailure(t *testing.T) {
	const note = "检查订单金额"
	e, f, p, _ := rejectedGoalCorrection(t, note)
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return "new test failure", agent.ErrTestFailed
	}
	if err := e.Action(p.ID, "retry"); err != nil || !e.step(t.Context()) || p.Status != "queued" ||
		len(f.requested) != 3 || !strings.Contains(p.Feedback, "new test failure") || strings.Contains(p.Feedback, note) {
		t.Fatal("old decision displaced a newer test failure", err, p.Status, p.Error)
	}
}

func TestApprovalFeedbackPRGuards(t *testing.T) {
	for _, mode := range []string{"private", "narrower"} {
		t.Run(mode, func(t *testing.T) {
			note := "local-instruction"
			if mode == "private" {
				note += " password: example-only"
			}
			e, f, p, _ := rejectedGoalCorrection(t, note)
			if mode == "narrower" {
				e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
			}
			if err := e.Action(p.ID, "retry"); err != nil || !e.step(t.Context()) || len(f.requested) != 3 {
				t.Fatal("missing correction", err)
			}
			got := f.requested[2].Feedback
			if strings.Contains(got, "local-instruction") || strings.Contains(got, "example-only") ||
				mode == "narrower" && !strings.Contains(got, "Repository policy changed") {
				t.Fatal("restricted feedback reached the writer")
			}
		})
	}
	t.Run("ordinary PR signal", func(t *testing.T) {
		e, f, p := queuedCorrection(t)
		// A quote embedded in PR text cannot turn it into a local decision.
		f.status = taskSignal(p, "changes_requested", "人工退回 · "+strings.Repeat("新", 1100))
		want := agent.Task{Feedback: clip("changes_requested: "+f.status.Feedback, 3000)}
		want.IncludePreviousAttempt(p.Diff)
		if !e.step(t.Context()) || len(f.requested) != 2 || f.requested[1].Feedback != want.Feedback {
			t.Fatal("ordinary PR feedback was not replaced and bounded")
		}
	})
}
