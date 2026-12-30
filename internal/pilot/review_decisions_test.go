package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestReviewDecisionSettlementAndRecovery(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"reviewer":{"fallback":{"model":"standby"}}}}`)
	f.reject = true
	job := e.db.Tasks[0]
	repeatStep(t, e, job, "queued", 1)
	if len(job.Calls) != 2 || len(f.publications) != 0 || len(e.db.Pending) != 0 || len(e.db.ReviewCandidates) != 0 ||
		bool(job.Calls[0].ReviewRejected) || !bool(job.Calls[1].ReviewRejected) || job.Calls[1].Status != "ok" ||
		job.Calls[1].Fallback || job.Calls[1].Usage.Output != 50 || job.Repetition.Stage != "review" {
		t.Fatal("wrong verdict, publication or retry", job.Calls)
	}
	checkCallSpend(t, .00015, job.Cost, e.db.Spent, e.db.RepoSpend[job.Repo])
	checkCallSpend(t, .00005, job.Calls[1].Cost, e.db.RoleSpend["reviewer"])
	raw := callSnapshot(t, e)
	if CheckReviewDecisions("live", bytes.NewReader(raw)) != nil {
		t.Fatal("live decision capability check")
	}
	x, xf := bootCallSnapshot(t, e, raw)
	id := job.ID
	for _, engine := range []*Engine{e, x} {
		views, ok := engine.AttemptViews(id)
		if !ok || len(views) != 1 || views[0].CallsIncomplete || !slices.Equal(views[0].AgentCalls, job.Calls) ||
			views[0].Status != "retry" || views[0].Review != "" {
			t.Fatal("attempt history changed the verdict")
		}
		logs := readLogs(t, engine, AdminEntry(), LogQuery{Kind: "call", Q: "审查要求修改"})
		if len(logs.Events) != 1 || !logs.Events[0].ReviewRejected || logs.Events[0].Status != "ok" ||
			strings.Contains(logs.Events[0].Message, "check y") {
			t.Fatal("missing decision or private feedback in call log")
		}
		m, u := engine.Metrics(), engine.ProviderOverview().Providers[0].Usage
		if m.OK != 2 || m.Failed != 0 || u.Calls != 2 || u.Errors != 0 || u.Input != 100 || u.Output != 50 {
			t.Fatal("review veto counted as provider failure or dropped from usage")
		}
	}
	xf.reject = true
	repeatStep(t, x, x.find(id), "failed", 0)
	if len(xf.publications) != 0 || x.step(t.Context()) || !strings.Contains(x.find(id).Error, "连续 2 次") {
		t.Fatal("lost repeated rejection protection")
	}
	checkCallSpend(t, .0003, x.db.Spent, x.find(id).Cost)
	x.cfg.Repos[0].ExcludePaths = []string{"src/y"}
	for _, mode := range []string{"full", "report", "detail"} {
		var v TaskView
		var err error
		if mode == "detail" {
			v, err = x.TaskDetail(AdminEntry(), id, "")
		} else {
			v, err = x.StateView(AdminEntry(), mode, "")
		}
		if err != nil || bytes.Contains(v.Body, []byte("review_rejected")) || !bytes.Contains(v.Body, []byte("prompt_tokens")) {
			t.Fatal("hidden decision or missing accounting", mode, err)
		}
	}
	if readLogs(t, x, AdminEntry(), LogQuery{Kind: "call", Q: "审查要求修改"}).Total != 0 || !x.find(id).Calls[1].ReviewRejected {
		t.Fatal("hidden verdict searchable or cleared from the ledger")
	}
}

func TestReviewDecisionParallelAndFallback(t *testing.T) {
	for _, tc := range []struct {
		name, roles string
		fallback    bool
		repeats     int
	}{
		{"parallel", `"reviewer":{"model":"review"},"specialists":[{"name":"QA","stage":"review","enabled":true,"model":"QA","parallel":true}]`, false, 0},
		{"backup", `"reviewer":{"model":"review","fallback":{"model":"QA"}}`, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, models := startReview(t, `{"workflow":{"pause_review_failure":true},"agents":{"main":{"model":"code"},`+tc.roles+`}}`)
			// The primary returns HTTP 503. QA returns a valid rejection.
			models.bad = "refusal"
			task := e.db.Tasks[0]
			if !e.step(t.Context()) || task.Status != "queued" || len(task.Calls) != 3 || len(repo.publications) != 0 ||
				len(e.db.ReviewCandidates) != 0 || task.Repetition.Count != tc.repeats {
				t.Fatal("mixed failures must not authorize re-review or count as a repeated verdict", task.Status, task.Calls)
			}
			for _, call := range task.Calls {
				rejected := call.Model == "QA"
				if bool(call.ReviewRejected) != rejected || (call.Status == "failed") != (call.Model == "review") ||
					call.Fallback != (rejected && tc.fallback) {
					t.Fatal("incorrect per-call outcome", call)
				}
			}
			checkCallSpend(t, .0002, e.db.Spent, task.Cost)
			if u := e.ProviderOverview().Providers[0].Usage; u.Calls != 3 || u.Errors != 1 || e.reserved != 0 {
				t.Fatal("failed provider attempt and QA verdict conflated", u)
			}
			callSnapshot(t, e)
		})
	}
}

func TestReviewDecisionAfterRateLimit(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"reviewer":{"model":"critic","rate_limit_retries":1,"retry_delay_seconds":1,"fallback":{"model":"standby"}}}}`)
	requests := 0
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		requests++
		var req struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "critic" {
			t.Fatal("unexpected request or failover")
		}
		if requests == 1 {
			return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		const raw = `{"choices":[{"message":{"content":"{\"approved\":false,\"feedback\":\"fix tests\"}"}}],"usage":{"prompt_tokens":20,"completion_tokens":5}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})}}
	ctx, job := callJob(t, e)
	if err := e.stage(ctx, job.ID, "reviewing", "review", nil, ""); err != nil {
		t.Fatal(err)
	}
	path := job.dispatch.route(false)
	_, err := e.inspect(ctx, job, path, agent.Task{Files: map[string]string{"src/y": "old"}}, agent.Proposal{Changes: map[string]string{"src/y": "new"}})
	if !slices.Equal(rejectingRoles(err), []string{"审查"}) || requests != 2 || len(e.find(job.ID).Calls) != 1 || len(f.publications) != 0 {
		t.Fatal("rejection after retry was not definitive", err)
	}
	// Inspect before the worker releases its remaining reservations.
	c := e.find(job.ID).Calls[0]
	if !c.ReviewRejected || c.Status != "ok" || c.RateLimitRetries != 1 || e.Metrics().RateLimitRetries != 1 ||
		e.allowance.claims[job.ID]["审查"].remaining != 0 || e.reserved != path.writer.estimate() {
		t.Fatal("standby budget still held or wrong retry attribution", c)
	}
	checkCallSpend(t, .000025, c.Cost, e.db.Spent)
	callSnapshot(t, e)
}

func TestReviewDecisionExactErrorOnly(t *testing.T) {
	veto := &reviewRefusal{role: "审查", feedback: "reject"}
	for _, problem := range []error{errors.Join(veto, context.DeadlineExceeded), fmt.Errorf("adapter: %w", veto), errors.New(veto.Error())} {
		e, _ := liveHarness(t)
		ctx, job := callJob(t, e)
		if err := e.stage(ctx, job.ID, "reviewing", "review", nil, ""); err != nil {
			t.Fatal(err)
		}
		err := e.invoke(ctx, job, job.dispatch.route(false).after[0], func(Models) (agent.Usage, error) {
			return agent.Usage{Input: 10}, problem
		})
		calls := e.find(job.ID).Calls
		if !errors.Is(err, problem) || len(calls) != 1 || calls[0].Status != "failed" || bool(calls[0].ReviewRejected) {
			t.Fatal("ambiguous or wrapped failure misclassified", calls)
		}
	}
}

func TestReviewDecisionStoredValidation(t *testing.T) {
	e, f := liveHarness(t)
	f.reject = true
	repeatStep(t, e, e.db.Tasks[0], "queued", 1)
	raw := callSnapshot(t, e)
	const marker = `"review_rejected":true`
	if bytes.Count(raw, []byte(marker)) != 1 || CheckReviewDecisions("demo", bytes.NewReader(raw)) == nil {
		t.Fatal("missing or misplaced decision")
	}
	reject := func(mode string, data []byte) {
		t.Helper()
		if CheckState(mode, bytes.NewReader(data)) == nil || CheckReviewDecisions(mode, bytes.NewReader(data)) == nil {
			t.Fatal("accepted invalid decision")
		}
	}
	for _, bad := range []string{`"review_rejected":null`, `"review_rejected":false`, `"review_rejected":"true"`, `"review_rejected":1`,
		`"REVIEW_REJECTED":true`, marker + "," + marker} {
		reject("live", bytes.Replace(raw, []byte(marker), []byte(bad), 1))
	}
	for _, mutate := range []func(*State, *CallRecord){
		func(s *State, _ *CallRecord) { s.Schema = 9 },
		func(_ *State, c *CallRecord) { c.Stage = "code" },
		func(_ *State, c *CallRecord) { c.Status = "failed" },
		func(_ *State, c *CallRecord) { c.Status = "simulated" },
		func(_ *State, c *CallRecord) { c.Fallback, c.RateLimitRetries = true, 1 },
	} {
		db := readCallState(t, raw)
		mutate(&db, &db.Tasks[0].Calls[1])
		reject("live", encodeCallState(t, db))
	}
	// Older failures did not distinguish a veto from a transport failure.
	old := readCallState(t, raw)
	c := &old.Tasks[0].Calls[1]
	c.Status, c.ReviewRejected = "failed", false
	legacy := encodeCallState(t, old)
	if CheckState("live", bytes.NewReader(legacy)) != nil || CheckReviewDecisions("live", bytes.NewReader(legacy)) == nil {
		t.Fatal("legacy failure treated as a decision")
	}
	x, _ := bootCallSnapshot(t, e, legacy)
	if x.db.Tasks[0].Calls[1].Status != "failed" || x.db.Tasks[0].Calls[1].ReviewRejected {
		t.Fatal("invented a verdict on startup")
	}
	cfg := e.defaults
	cfg.Data = t.TempDir()
	path := filepath.Join(cfg.Data, "live.json")
	bad := bytes.Replace(raw, []byte(marker), []byte(`"review_rejected":null`), 1)
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(cfg, f, f, e.test); err == nil {
		opened.Close()
		t.Fatal("opened malformed decision")
	}
	if stored, err := os.ReadFile(path); err != nil || !bytes.Equal(stored, bad) {
		t.Fatal("invalid volume rewritten", err)
	}
}

func TestReviewDecisionExcludedFromDemoAndPlanning(t *testing.T) {
	e := offline(t)
	if _, err := e.ScanRepository(t.Context(), "todo", "demo/checkout"); err != nil || !e.step(t.Context()) {
		t.Fatal("demo dispatch", err)
	}
	demo := encodeCallState(t, e.db)
	if bytes.Contains(demo, []byte("review_rejected")) || CheckState("demo", bytes.NewReader(demo)) != nil {
		t.Fatal("demo generated a review decision")
	}
	e.db.Tasks[0].Calls[1].Status, e.db.Tasks[0].Calls[1].ReviewRejected = "ok", true
	if CheckState("demo", bytes.NewReader(encodeCallState(t, e.db))) == nil {
		t.Fatal("accepted a live verdict on demo")
	}
	x := openPlanning(t, t.TempDir(), &planFixture{recorder: &recorder{}})
	if _, err := x.DecomposeGoal(t.Context(), planningRequest(t, x)); err != nil {
		t.Fatal(err)
	}
	x.db.Plans[0].Call.ReviewRejected = true
	raw := encodeCallState(t, x.db)
	if CheckState("live", bytes.NewReader(raw)) == nil || CheckReviewDecisions("live", bytes.NewReader(raw)) == nil {
		t.Fatal("accepted review outcome on a paid goal decomposition")
	}
}
