package pilot

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"forgepilot/internal/agent"
)

// A missing tail may have contained the provider's usage. An ambiguous
// reviewer failure must not turn into a fallback, a saved patch or a PR.
func TestIncompleteRejectionReviewSettlement(t *testing.T) {
	e, repo, models := startReview(t, reviewPolicy)
	client := e.models.(*agent.Client)
	client.HTTPClient.Transport = settingsTransport(func(r *http.Request) (*http.Response, error) {
		reply, err := models.RoundTrip(r)
		if err == nil && reply.StatusCode == http.StatusServiceUnavailable {
			reply.Body.Close()
			reply.Body = io.NopCloser(io.MultiReader(strings.NewReader(`{"error":"private-cutoff","usage":`), iotest.ErrReader(io.ErrUnexpectedEOF)))
		}
		return reply, err
	})
	estimate := e.cfg.route(false).after[0].callEstimate()
	if !e.step(t.Context()) || !slices.Equal(models.calls, []string{"plan", "code", "review"}) ||
		models.tests != 1 || len(repo.publications) != 0 {
		t.Fatal("review repeated or published", models.calls)
	}
	raw := callSnapshot(t, e)
	if bytes.Contains(raw, []byte("private-cutoff")) {
		t.Fatal("stored partial diagnostic")
	}
	x, xf := bootCallSnapshot(t, e, raw)
	for _, engine := range []*Engine{e, x} {
		job := engine.db.Tasks[0]
		if job.Status != "failed" || !job.interruptedCall() || len(job.Calls) != 3 || len(engine.db.Pending) != 0 ||
			len(engine.db.ReviewCandidates) != 0 || len(engine.db.Inflight) != 0 || engine.reserved != 0 || engine.step(t.Context()) {
			t.Fatal("unsettled review", job.Status, job.Error)
		}
		last := job.Calls[2]
		if !last.Estimated || last.Fallback || last.Status != "failed" || last.RateLimitRetries != 0 || last.Usage != (agent.Usage{}) {
			t.Fatal("unexpected metering", last)
		}
		checkCallSpend(t, estimate, last.Cost, engine.db.RoleSpend["reviewer"])
		checkCallSpend(t, .0002+estimate, job.Cost, engine.db.Spent, engine.db.RepoSpend[job.Repo])
	}
	if len(xf.requested)+len(xf.publications) != 0 {
		t.Fatal("recovered task replayed")
	}
}

func TestIncompleteRejectionPlanSettlement(t *testing.T) {
	for _, mode := range []string{"oversized", "truncated", "empty-usage"} {
		t.Run(mode, func(t *testing.T) { checkInterruptedPlan(t, mode) })
	}
}

func checkInterruptedPlan(t *testing.T, mode string) {
	t.Helper()
	e := openPlanning(t, t.TempDir(), &planFixture{recorder: &recorder{}})
	var requests atomic.Int32
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		requests.Add(1)
		status := http.StatusServiceUnavailable
		var body io.Reader
		switch mode {
		case "oversized":
			status = http.StatusTooManyRequests
			body = strings.NewReader(`{"usage":{"prompt_tokens":1,"completion_tokens":1}}` + strings.Repeat(" ", 256<<10))
		case "truncated":
			body = io.MultiReader(strings.NewReader(`{"error":`), iotest.ErrReader(io.ErrUnexpectedEOF))
		case "empty-usage":
			body = io.MultiReader(strings.NewReader(`{"error":"busy"}`), iotest.ErrReader(io.ErrUnexpectedEOF))
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(body)}, nil
	})
	client := &agent.Client{APIKey: "test-only", HTTPClient: &http.Client{Transport: tr}}
	e.models = client
	req := planningRequest(t, e)
	if result, err := e.DecomposeGoal(t.Context(), req); err == nil || len(result.Steps) != 0 {
		t.Fatal("accepted incomplete rejection")
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || requests.Load() != 1 {
		t.Fatal("repeated plan request before restart")
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models = client
	if _, err := x.DecomposeGoal(t.Context(), req); err == nil || requests.Load() != 1 {
		t.Fatal("plan requested twice")
	}
	for _, engine := range []*Engine{e, x} {
		if len(engine.db.Plans) != 1 || len(engine.db.Tasks)+len(engine.db.Goals) != 0 || engine.reserved != 0 {
			t.Fatal("planning authorization not settled")
		}
		p := engine.db.Plans[0]
		if !p.Estimated || p.Estimate <= 0 || p.Rejection != "" || p.Call.Status != "failed" || p.Call.Usage != (agent.Usage{}) {
			t.Fatal("trusted an incomplete usage report", p.Call)
		}
		checkCallSpend(t, p.Estimate, p.Call.Cost, engine.db.Spent, engine.db.RepoSpend[req.Repo], engine.db.RoleSpend["planner"])
	}
}
