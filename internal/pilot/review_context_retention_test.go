package pilot

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

type retainedContextModel struct {
	*contextModel
	tests      int
	reviews    int
	adapterErr error
}

func (m *retainedContextModel) Review(ctx context.Context, req agent.Task, patch agent.Proposal) (agent.Review, error) {
	m.reviews++
	if m.adapterErr != nil {
		return agent.Review{Usage: agent.Usage{Input: 70}}, m.adapterErr
	}
	if req.Advice != "" || req.Feedback != "" {
		return agent.Review{}, fmt.Errorf("a one-shot review inherited the writer handoff")
	}
	return m.recorder.Review(ctx, req, patch)
}

const tightReviewContext = `{"agents":{
    "planner":{"enabled":true},
    "specialists":[
        {"name":"second","stage":"review","enabled":true,"when":"first","context_kib":8},
        {"name":"repair-only","stage":"review","enabled":true,"when":"repair","context_kib":8}
    ]}}`

func escapedReviewTask(t *testing.T) (*Engine, *reviewRepo, *retainedContextModel) {
	t.Helper()
	e, base := liveHarness(t)
	applyPolicy(t, e, tightReviewContext)
	repo := &reviewRepo{base, reviewBase, "old"}
	model := &retainedContextModel{contextModel: &contextModel{recorder: base, largePatch: true}}
	e.forge, e.models = repo, model
	e.test = func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		model.tests++
		want := "new"
		if model.largePatch {
			want = strings.Repeat("<", 1400)
		}
		if files["src/y"] != want {
			t.Fatal("sandbox received a different proposal")
		}
		return "", nil
	}
	return e, repo, model
}

func TestReviewContextRetainsEscapedPatchAcrossRestart(t *testing.T) {
	e, repo, m := escapedReviewTask(t)
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "failed" || task.ReviewStop != reviewService || task.Attempt != 1 ||
		task.Max <= 1 || task.Feedback != "" || !strings.Contains(task.Error, "上下文") ||
		m.tests != 1 || m.reviews != 0 || m.advisors != 1 || len(m.requested) != 1 || len(task.Calls) != 2 ||
		len(repo.publications) != 0 || len(e.db.Pending) != 0 || len(e.db.Inflight) != 0 || e.step(t.Context()) {
		t.Fatal("local review preflight did not stop before calling any reviewer", task.Status, task.Error, task.Calls)
	}
	checkCallSpend(t, .0002, task.Cost, e.db.Spent)
	checkCallSpend(t, 0, e.reserved)
	c := e.db.ReviewCandidates[task.ID]
	if !c.matches(task) || c.AuthorizedRevision != "" || c.Changes["src/y"] != strings.Repeat("<", 1400) {
		t.Fatal("missing tested patch or invalid consent")
	}
	// The input to an independent retry excludes planner advice but includes
	// the original file and the escaped after-image. Raw patch bytes fit.
	req := m.requested[0]
	if req.Advice == "" {
		t.Fatal("missing planner handoff")
	}
	req.Advice = ""
	size, err := agent.ReviewInputBytes(req, agent.Proposal{Changes: c.Changes})
	if err != nil || size <= 8<<10 || int(c.InputBytes) != size {
		t.Fatal("incorrect review-only input measurement", size, c.InputBytes, err)
	}
	raw := callSnapshot(t, e)
	for _, n := range []reviewInputSize{0, c.InputBytes - 1} {
		db := readCallState(t, raw)
		changed := c
		changed.InputBytes = n
		db.ReviewCandidates[task.ID] = changed
		if changed.matches(task) || CheckState("live", bytes.NewReader(encodeCallState(t, db))) == nil {
			t.Fatal("measurement change did not invalidate the saved digest", n)
		}
	}

	x, _ := bootCallSnapshot(t, e, raw)
	x.forge, x.models = repo, m
	blocked := reviewQuote(t, x)
	if !blocked.ContextBlocked || !strings.Contains(blocked.BlockedReason, "上下文") || blocked.Queued || blocked.Revision != "" || blocked.SourceAttempt != 1 {
		t.Fatal("context-blocked review offered authorization", blocked)
	}
	before := digest(x.db)
	for _, revision := range []string{"", strings.Repeat("a", 64)} {
		if err := x.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{revision, true}); err == nil || err.Error() != blocked.BlockedReason {
			t.Fatal("blocked review accepted or lost reason", err)
		}
	}
	if x.step(t.Context()) || digest(x.db) != before || x.reserved != 0 || m.tests != 1 || m.reviews != 0 {
		t.Fatal("blocked retry consumed work")
	}
	// The serialized input fits 11 KiB on its own. The current specialist's
	// resolved template takes enough space to keep that limit blocked.
	applyPolicy(t, x, fmt.Sprintf(`{"prompt_templates":[{"id":"guide","name":"Guide","body":%q}],
        "agents":{"specialists":[{"name":"second","stage":"review","enabled":true,
        "context_kib":11,"prompt_template":"guide"}]}}`, strings.Repeat("a", 3500)))
	if q := reviewQuote(t, x); !q.ContextBlocked || q.Revision != "" || x.step(t.Context()) {
		t.Fatal("ignored the active review template", q)
	}
	// Leave the inactive repair-only reviewer at 8 KiB. Only the selected
	// first-review path should be consulted for this quote.
	applyPolicy(t, x, strings.Replace(tightReviewContext, `"context_kib":8`, `"context_kib":11`, 1))
	q := reviewQuote(t, x)
	if q.ContextBlocked || q.BlockedReason != "" || q.Revision == "" || q.Queued || x.step(t.Context()) {
		t.Fatal("updated context should require fresh confirmation", q)
	}
	enqueueReview(t, x)
	y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
	y.forge, y.models = repo, m
	task = y.find(task.ID)
	if !y.step(t.Context()) || task.Status != "awaiting_approval" || y.cfg.Approval || task.ApprovalID == "" ||
		task.Attempt != 2 || m.tests != 2 || m.advisors != 1 || len(m.requested) != 1 || m.reviews != 2 ||
		len(task.Calls) != 4 || task.Calls[2].Name != "审查" || task.Calls[3].Name != "second" ||
		len(repo.publications) != 0 || len(y.db.ReviewCandidates) != 0 || y.db.Pending[task.ID].Changes["src/y"] != c.Changes["src/y"] {
		t.Fatal("retry skipped review, repeated paid work or bypassed approval", task.Status, task.Error, task.Calls)
	}
	checkCallSpend(t, .0003, task.Cost, y.db.Spent)
	checkCallSpend(t, 0, y.reserved)
	callSnapshot(t, y)
}

func TestReviewContextRetentionRequiresLocalPreflight(t *testing.T) {
	for _, mode := range []string{"adapter", "invalid-base"} {
		t.Run(mode, func(t *testing.T) {
			e, repo, m := escapedReviewTask(t)
			wantReviews := 0
			if mode == "adapter" {
				// A matching error after dispatch is not a no-charge gate.
				m.largePatch = false
				m.adapterErr = fmt.Errorf("review adapter: %w", agent.ErrTaskContext)
				wantReviews = 1
			} else {
				repo.sha = strings.Repeat("0", 40)
			}
			task := e.db.Tasks[0]
			if !e.step(t.Context()) || task.Status != "failed" || task.Attempt != 1 || task.Max <= 1 ||
				m.tests != 1 || m.reviews != wantReviews || len(task.Calls) != 2+wantReviews ||
				len(e.db.ReviewCandidates) != 0 || e.reviewQuoteLocked(AdminEntry(), task) != nil ||
				len(e.db.Pending) != 0 || len(repo.publications) != 0 || e.step(t.Context()) {
				t.Fatal("invalid candidate or automatic retry", task.Status, task.Error, task.Calls)
			}
			checkCallSpend(t, .0002+.00007*float64(wantReviews), task.Cost, e.db.Spent)
			checkCallSpend(t, 0, e.reserved)
			callSnapshot(t, e)
		})
	}
}
