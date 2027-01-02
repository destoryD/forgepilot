package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

type planFixture struct {
	*recorder
	requests atomic.Int32
	run      func(context.Context) (agent.GoalDraft, error)
}

func (p *planFixture) ValidateGoalBrief(b agent.GoalBrief) error {
	return new(agent.Client).ValidateGoalBrief(b)
}
func (p *planFixture) Decompose(ctx context.Context, _ agent.GoalBrief) (agent.GoalDraft, error) {
	p.requests.Add(1)
	if p.run != nil {
		return p.run(ctx)
	}
	return agent.GoalDraft{
		Steps: []agent.GoalStep{{Title: "Design"}, {Title: "Implement", DependsOn: []int{1}}},
		Usage: agent.Usage{Input: 200, Output: 80, CacheRead: 50, CacheWrite: 25},
	}, nil
}

func openPlanning(t *testing.T, dir string, f *planFixture) *Engine {
	t.Helper()
	cfg := Defaults()
	cfg.Mode, cfg.Model, cfg.Data, cfg.Endpoint = "live", "writer", dir, "https://example.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 2
	cfg.Team = &AgentTeam{Planner: OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "planner", DailyUSD: 3, MaxTokens: 1024, CacheReadPrice: .5, CacheWritePrice: 2, Concurrency: 1}}}
	cfg.Repos = []Repo{{Name: "test/project", Base: "main", Image: "test", Command: []string{"test"}, Paths: []string{"src/"}, DailyUSD: 4}}
	e, err := Open(cfg, f, f, func(context.Context, string, []string, map[string]string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func planningRequest(t *testing.T, e *Engine) PlanRequest {
	t.Helper()
	input := PlanInput{Repo: e.cfg.Repos[0].Name, GoalBrief: agent.GoalBrief{Title: "private request title", Description: "do not put the brief into history"}}
	q, err := e.PreviewPlan(input)
	if err != nil || q.Revision == "" || q.Provider != "default" || q.Model != "planner" || q.Estimate != float64((8192+2656)*2+1024*2)/1e6 {
		t.Fatal(q, err)
	}
	return PlanRequest{PlanInput: input, Revision: q.Revision, Key: "sample-idempotent-plan", Confirm: true}
}

func TestGoalPlanningReceiptRestartAndScope(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	dir := t.TempDir()
	e := openPlanning(t, dir, f)
	req := planningRequest(t, e)
	if f.requests.Load() != 0 || len(e.db.Plans) > 0 {
		t.Fatal("preview ran the planner")
	}
	got, err := e.DecomposeGoal(t.Context(), req)
	if err != nil || got.Replayed || got.Estimated || got.Cost != .00036 || len(got.Steps) != 2 {
		t.Fatal(got, err)
	}
	got.Steps[1].DependsOn[0] = 2
	got.Steps[0].Title = "tamper"
	if len(e.db.Tasks)+len(e.db.Goals)+len(f.publications) != 0 || e.db.Today != 0 || e.db.Spent != got.Cost || e.db.RoleSpend["planner"] != got.Cost || e.db.RepoSpend["test/project"] != got.Cost {
		t.Fatal("charge and admission must be separate")
	}
	if len(e.db.Access.Audit) != 1 || e.db.Access.Audit[0].Action != "goal.plan" {
		t.Fatal("missing planning authorization")
	}
	if m := e.Metrics(); m.OK != 1 || m.Active != 0 || m.InputTokens != 200 || m.CacheWriteTokens != 25 || m.OutputTokens != 80 {
		t.Fatal(m)
	}
	body, _ := e.View()
	history, _ := json.Marshal(e.PlanHistory())
	raw, _ := os.ReadFile(e.path)
	for _, s := range []string{req.Key, req.Title, req.Description} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal("raw brief or key in state")
		}
	}
	for _, b := range [][]byte{body, history} {
		if bytes.Contains(b, []byte("Implement")) || bytes.Contains(b, []byte("goal_plans")) || bytes.Contains(b, []byte("key_digest")) {
			t.Fatal("private draft or receipt revealed")
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored := openPlanning(t, dir, f)
	viewer := reportDelegate(t, restored, "viewer")
	full, err := restored.StateView(AdminEntry(), "report", "")
	if err != nil || !bytes.Contains(full.Body, []byte("planning_calls")) || bytes.Contains(full.Body, []byte("Implement")) {
		t.Fatal("root report")
	}
	delegated, err := restored.StateView(viewer, "report", full.ETag)
	if err != nil || delegated.Body == nil || full.ETag == delegated.ETag || bytes.Contains(delegated.Body, []byte("planning_calls")) {
		t.Fatal("delegated report leaked plan")
	}
	restored.db.Paused = true
	remembered, err := restored.LookupPlan(req.PlanInput)
	if err != nil || !remembered.Replayed || len(remembered.Steps) != 2 {
		t.Fatal("lost draft lookup", err)
	}
	changed := req.PlanInput
	changed.Description += " different"
	if _, err := restored.LookupPlan(changed); err == nil {
		t.Fatal("lookup accepted different brief")
	}
	restored.db.Paused = false
	replay, err := restored.DecomposeGoal(t.Context(), req)
	if err != nil || !replay.Replayed || replay.Steps[1].DependsOn[0] != 1 || replay.Steps[0].Title != "Design" || restored.db.Spent != got.Cost || f.requests.Load() != 1 {
		t.Fatal(replay, err)
	}
	req.Title = "new request"
	if _, err = restored.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 {
		t.Fatal("key not bound")
	}
	req.Key = "fresh-idempotent-key"
	if _, err = restored.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 {
		t.Fatal("stale preview")
	}
}

func TestGoalLookupAfterTaskQuotaExhaustion(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	dir := t.TempDir()
	e := openPlanning(t, dir, f)
	req := planningRequest(t, e)
	draft, err := e.DecomposeGoal(t.Context(), req)
	if err != nil || draft.Replayed || draft.Cost <= 0 || len(draft.Steps) != 2 {
		t.Fatal(draft, err)
	}
	slots := e.GoalBoard().Remaining
	if slots < 1 {
		t.Fatal("expected room for manual tasks")
	}
	for i := range slots {
		if err := e.Create(req.Repo, fmt.Sprintf("Independent task %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored := openPlanning(t, dir, f)
	if restored.GoalBoard().Remaining != 0 || restored.Create(req.Repo, "Excess task", "") == nil {
		t.Fatal("daily task quota must be exhausted")
	}
	for range 2 {
		got, err := restored.LookupPlan(req.PlanInput)
		if err != nil || !got.Replayed || got.Remaining != 0 || got.Cost != draft.Cost ||
			len(got.Steps) != 2 || got.Steps[0].Title != "Design" ||
			len(got.Steps[1].DependsOn) != 1 || got.Steps[1].DependsOn[0] != 1 {
			t.Fatal(got, err)
		}
	}
	if f.requests.Load() != 1 || restored.db.Spent != draft.Cost || len(restored.db.Plans) != 1 ||
		len(restored.db.Tasks) != slots || len(restored.db.Goals) != 0 || restored.db.Today != slots {
		t.Fatal("lookup changed charges, draft history or task admission")
	}
}

func TestGoalPlanningAdmissionAndCancellation(t *testing.T) {
	started := make(chan struct{})
	f := &planFixture{recorder: &recorder{}, run: func(ctx context.Context) (agent.GoalDraft, error) {
		close(started)
		<-ctx.Done()
		return agent.GoalDraft{}, ctx.Err()
	}}
	e := openPlanning(t, t.TempDir(), f)
	req := planningRequest(t, e)
	e.cfg.Workers = 1
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil {
		t.Fatal("configuration changed")
	}
	req = planningRequest(t, e)
	q, _ := e.PreviewPlan(req.PlanInput)
	if err := e.Create(req.Repo, "waiting", ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := e.DecomposeGoal(ctx, req); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request rejected %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("planner never started")
	}
	if _, _, ok := e.claim(t.Context()); ok {
		t.Fatal("double-dispatched worker")
	}
	if m := e.Metrics(); m.Active != 1 || m.Reserved != q.Estimate || m.Spent != 0 {
		t.Fatal(m)
	}
	e.mu.Lock()
	load, role := e.currentRepoLoad()[req.Repo], e.dailyCommitted("planner")
	seat := e.allowance.available(&modelSeat{slot: "planner", roleLimit: 1})
	e.mu.Unlock()
	if load.Running != 1 || role != q.Estimate || load.Reserved != q.Estimate || seat {
		t.Fatal(load, role, seat)
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || !strings.Contains(err.Error(), "生成") {
		t.Fatal(err)
	}
	other := req
	other.Key = "another-idempotency-key"
	if _, err := e.DecomposeGoal(t.Context(), other); err == nil {
		t.Fatal("concurrent charge")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled plan succeeded")
	}
	if m := e.Metrics(); m.Active != 0 || m.Reserved != 0 || m.Spent != q.Estimate || m.Failed != 1 {
		t.Fatal(m)
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 1 || len(e.allowance.claims)+len(e.allowance.seats) != 0 {
		t.Fatal("duplicate charge or leaked hold")
	}
}

func TestGoalPlanningCrashConsumesEstimateOnce(t *testing.T) {
	dir := t.TempDir()
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, dir, f)
	req := planningRequest(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	offer, _, err := e.startPlan(ctx, cancel, req)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		e = openPlanning(t, dir, f)
		if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 0 {
			t.Fatal("replayed interrupted request")
		}
		h := e.PlanHistory()
		if m := e.Metrics(); m.PlanningEstimatedUSD != offer.Estimate || m.PlanningInterrupted != 1 || m.PlanningEstimated != 1 || m.Failed != 0 {
			t.Fatal("incorrect recovery metrics", m)
		}
		if len(h) != 1 || h[0].Call.Status != "interrupted" || !h[0].Estimated || offer.Estimate != e.db.Spent || e.db.Spent != e.db.RoleSpend["planner"] || e.db.Spent != e.db.RepoSpend[req.Repo] {
			t.Fatal(h, e.db.Spent)
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
	e.db.Plans[0].Steps = []GoalStep{{Title: "unexpected"}}
	b, _ := json.Marshal(e.db)
	if CheckState("live", bytes.NewReader(b)) == nil {
		t.Fatal("corrupt interrupted receipt accepted")
	}
}

func TestGoalPlanningBudgetAndInvalidResults(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	req := planningRequest(t, e)
	for _, change := range []func(*PlanRequest){
		func(r *PlanRequest) { r.Confirm = false },
		func(r *PlanRequest) { r.Key = "bad" },
		func(r *PlanRequest) { r.Description = "new" },
		func(r *PlanRequest) { r.Title = "password: private-value" },
		func(r *PlanRequest) { r.Repo = "other/project" },
	} {
		invalid := req
		change(&invalid)
		if _, err := e.DecomposeGoal(t.Context(), invalid); err == nil {
			t.Fatal("invalid request")
		}
	}
	for _, set := range []func(float64){
		func(v float64) { e.db.RoleSpend = map[string]float64{"planner": 3 * v} },
		func(v float64) { e.db.RepoSpend = map[string]float64{req.Repo: 4 * v} },
		func(v float64) { e.reserved = e.cfg.Budget * v },
	} {
		set(1)
		if _, err := e.DecomposeGoal(t.Context(), req); err == nil {
			t.Fatal("unfunded call")
		}
		set(0)
	}
	if f.requests.Load() != 0 || e.db.Spent != 0 || len(e.db.Plans) != 0 {
		t.Fatal("rejections charged")
	}
	f.run = func(context.Context) (agent.GoalDraft, error) {
		return agent.GoalDraft{Steps: []agent.GoalStep{{Title: "circular", DependsOn: []int{1}}}, Usage: agent.Usage{Output: 500}}, nil
	}
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || e.db.Spent != .001 {
		t.Fatal("bad plan admitted or unbilled")
	}
	f.run = func(context.Context) (agent.GoalDraft, error) {
		return agent.GoalDraft{Usage: agent.Usage{Input: 12500000}}, errors.New("private failure")
	}
	req.Key = "new-key-for-failure"
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || strings.Contains(err.Error(), "private failure") || math.Abs(e.db.Spent-12.501) > 1e-10 {
		t.Fatal("overage or error handling")
	}
	req.Key = "rejected-because-over"
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 2 {
		t.Fatal("overage ignored")
	}
}

func TestGoalPlanningPanicSettlesOnce(t *testing.T) {
	f := &planFixture{recorder: &recorder{}, run: func(context.Context) (agent.GoalDraft, error) {
		panic("private model details")
	}}
	e := openPlanning(t, t.TempDir(), f)
	req := planningRequest(t, e)
	for i := 0; i < 2; i++ {
		if _, err := e.DecomposeGoal(t.Context(), req); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	}
	if m := e.Metrics(); m.Active != 0 || m.Reserved != 0 || m.PlanningEstimated != 1 || m.PlanningEstimatedUSD != m.Spent || m.Failed != 1 || f.requests.Load() != 1 {
		t.Fatal("panic leaked a reservation or lost a charge", m)
	}
}

func TestGoalPlanningSDKBindingRejection(t *testing.T) {
	bound := "planner@" + strings.Repeat("a", 64)
	const rejected = `{"status":"rejected"}`
	for _, tc := range []struct {
		name, model string
		status      int
		reply       string
		estimated   bool
		cost        float64
		reason      planRejection
	}{
		{"mismatch", bound, 412, rejected, false, 0, planBinding},
		{"explicit-mismatch", "planner", 412, rejected, false, 0, planBinding},
		{"legacy-gateway", bound, 400, rejected, false, 0, planBinding},
		{"plain-alias", "planner", 400, rejected, false, 0, planRequestRejected},
		{"authentication", bound, 401, rejected, false, 0, planRequestRejected},
		{"forbidden", bound, 403, rejected, false, 0, planRequestRejected},
		{"payload", bound, 413, rejected, false, 0, planRequestRejected},
		{"timeout", bound, 408, rejected, false, 0, planUnavailable},
		{"rate", bound, 429, rejected, false, 0, planUnavailable},
		{"busy", bound, 503, rejected, false, 0, planUnavailable},
		{"extra", bound, 401, `{"status":"rejected","detail":"private"}`, true, 0, ""},
		{"duplicate", bound, 429, `{"status":"unknown","status":"rejected"}`, true, 0, ""},
		{"provider-lost", bound, 503, `{"status":"unknown"}`, true, 0, ""},
		{"empty-response", bound, 412, "", true, 0, ""},
		{"usage-reported", bound, 412, `{"status":"rejected","usage":{"input_tokens":12,"output_tokens":7}}`, false, .000026, ""},
		{"billed-failure", bound, 200, `{"status":"failed","usage":{"input_tokens":7,"output_tokens":0}}`, false, .000007, ""},
		{"oversized-output", bound, 200, `{"status":"failed","usage":{"input_tokens":43,"output_tokens":10,"cache_read_tokens":0}}`, false, .000063, ""},
		{"unknown-zero", bound, 502, `{"status":"unknown","usage":{"input_tokens":7,"output_tokens":0}}`, false, .000007, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &planFixture{recorder: &recorder{}}
			base := openPlanning(t, t.TempDir(), f)
			cfg := base.defaults
			cfg.Data, cfg.Protocol = t.TempDir(), agent.ProtocolAgentSDK
			team := *cfg.Team
			team.Planner.Model = tc.model
			cfg.Team = &team
			sends := 0
			client := &agent.Client{APIKey: "fixture-plan-key", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				sends++
				var job struct{ Model string }
				if r.Method != "POST" || r.URL.Path != "/v1/runs" || json.NewDecoder(r.Body).Decode(&job) != nil || job.Model != tc.model {
					t.Fatal("unexpected planning request", job.Model)
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			})}}
			open := func() *Engine {
				x, err := Open(cfg, f, client, base.test)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { x.Close() })
				return x
			}
			e := open()
			input := PlanInput{Repo: cfg.Repos[0].Name, GoalBrief: agent.GoalBrief{Title: "Plan a small change"}}
			// docs/agents.md: reserve the input budget at the highest rate.
			// This planner caps output below the global goal limit.
			const inputs = agent.GoalContextKiB*1024 + 2656
			outputs := min(agent.GoalMaxTokens, team.Planner.MaxTokens)
			reserveRate := max(cfg.InputPrice, team.Planner.CacheReadPrice, team.Planner.CacheWritePrice)
			reserve := (inputs*reserveRate + float64(outputs)*cfg.OutputPrice) / 1e6
			quote, err := e.PreviewPlan(input)
			if err != nil || quote.Model != tc.model || quote.Estimate != reserve || reserve <= 0 || sends != 0 {
				t.Fatal("preview", quote, err)
			}
			req := PlanRequest{PlanInput: input, Revision: quote.Revision, Confirm: true, Key: "sdk-planning-test-key"}
			want := tc.cost
			var estimatedUsage agent.Usage
			if tc.estimated {
				// A missing response consumes the reserve. An ambiguous JSON
				// response supplies estimated counts with no cache activity.
				want = reserve
				if json.Valid([]byte(tc.reply)) {
					estimatedUsage = agent.Usage{Input: inputs, Output: outputs}
					want = (inputs*cfg.InputPrice + float64(outputs)*cfg.OutputPrice) / 1e6
				}
			}
			// The same key cannot retry the run, including after restart.
			for i := 0; i < 3; i++ {
				if i == 2 {
					if err := e.Close(); err != nil {
						t.Fatal(err)
					}
					e = open()
				}
				got, err := e.DecomposeGoal(t.Context(), req)
				if err == nil || len(got.Steps) != 0 || sends != 1 || len(e.db.Access.Audit) != 1 ||
					len(e.db.Tasks)+len(e.db.Goals) != 0 || e.planCancel != nil || len(e.allowance.seats)+len(e.allowance.claims) != 0 || e.reserved != 0 {
					t.Fatal("rejected planning was dispatched again or retained resources", i, sends, err)
				}
				history := e.PlanHistory()
				if len(history) != 1 || history[0].Call.Status != "failed" || history[0].Call.Model != tc.model ||
					history[0].Estimate != quote.Estimate || history[0].Estimated != tc.estimated {
					t.Fatal("incorrect failure receipt", history)
				}
				if tc.estimated && history[0].Call.Usage != estimatedUsage || history[0].Call.CacheReadUSD != 0 || history[0].Call.CacheWriteUSD != 0 {
					t.Fatal("incorrect estimated usage or cache charges", history)
				}
				if tc.name == "unknown-zero" && history[0].Call.Usage != (agent.Usage{Input: 7}) {
					t.Fatal("zero output was replaced by a reservation", history)
				}
				if tc.name == "oversized-output" {
					u := history[0].Call.Usage
					if u.Input != 43 || u.Output != 10 || !u.CacheReported() || u.CacheRead != 0 || u.CacheWrite != 0 {
						t.Fatal("lost planning totals or known zero cache usage", history)
					}
				}
				if errors.Is(err, agent.ErrSDKBindingMismatch) != (tc.reason == planBinding) ||
					errors.Is(err, agent.ErrSDKRejected) != (tc.reason == planRequestRejected) ||
					errors.Is(err, agent.ErrSDKUnavailable) != (tc.reason == planUnavailable) ||
					history[0].Rejection != tc.reason || (want == 0) != (tc.reason != "") ||
					want == 0 && (!strings.Contains(err.Error(), "未计费") || history[0].Call.Usage != (agent.Usage{})) {
					t.Fatal("binding rejection lost its zero-cost result", err, history)
				}
				checkCallSpend(t, want, history[0].Call.Cost, e.db.Spent, e.db.RoleSpend["planner"], e.db.RepoSpend[req.Repo])
				if m := e.Metrics(); m.Failed != 1 || m.Active != 0 || m.Reserved != 0 || (m.PlanningEstimated == 1) != tc.estimated {
					t.Fatal(m)
				}
			}
		})
	}
}

func TestGoalPlanRejectionCode(t *testing.T) {
	e := &Engine{}
	var p planReceipt
	p.Call.Status = "failed"
	// Historical free failures share the message but have no durable proof.
	_, err := e.planResult(p, true)
	if !errors.Is(err, agent.ErrSDKBindingMismatch) || PlanRejectionCode(err) != "" ||
		PlanRejectionCode(agent.ErrSDKUnavailable) != "" {
		t.Fatal("legacy failure or gateway cause allowed a new request")
	}
	p.Rejection = planUnavailable
	_, err = e.planResult(p, false)
	if PlanRejectionCode(err) != "unavailable" || PlanRejectionCode(errors.Join(err, context.Canceled)) != "" {
		t.Fatal("expected a single pre-dispatch rejection")
	}
	for _, invalidate := range []func(*planReceipt){
		func(r *planReceipt) { r.Estimated = true },
		func(r *planReceipt) { r.Call.Estimated = true },
		func(r *planReceipt) { r.Call.Usage.Input = 1 },
		func(r *planReceipt) { r.Call.Cost = .1 },
		func(r *planReceipt) { r.Call.CacheReadUSD = .1 },
		func(r *planReceipt) { r.Call.Status = "interrupted" },
	} {
		changed := p
		invalidate(&changed)
		if _, err := e.planResult(changed, true); PlanRejectionCode(err) != "" {
			t.Fatal("conflicting evidence must not allow a new request")
		}
	}
}

func TestGoalPlanningSDKBindingErrorIdentity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		estimated bool
		free      bool
	}{
		{"wrapped", fmt.Errorf("planner: %w", agent.ErrSDKBindingMismatch), false, true},
		{"same-message", errors.New(agent.ErrSDKBindingMismatch.Error()), false, false},
		{"uncertain-usage", agent.ErrSDKBindingMismatch, true, false},
		{"mixed", errors.Join(agent.ErrSDKBindingMismatch, agent.ErrSDKRunFailed), false, false},
		{"bare-status", agent.ErrSDKRejected, false, false},
		{"bare-unavailable", agent.ErrSDKUnavailable, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &planFixture{recorder: &recorder{}, run: func(context.Context) (agent.GoalDraft, error) {
				return agent.GoalDraft{Estimated: tc.estimated}, tc.err
			}}
			e := openPlanning(t, t.TempDir(), f)
			req := planningRequest(t, e)
			_, err := e.DecomposeGoal(t.Context(), req)
			if err == nil || errors.Is(err, agent.ErrSDKBindingMismatch) != tc.free || len(e.db.Plans) != 1 {
				t.Fatal(err)
			}
			p := e.db.Plans[0]
			if p.Estimated == tc.free || tc.free && p.Call.Cost != 0 || !tc.free && p.Call.Cost != p.Estimate {
				t.Fatal("unexpected binding settlement", p)
			}
		})
	}
}

func TestGoalPlanningStorageFailurePreventsSend(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	req := planningRequest(t, e)
	e.path = t.TempDir()
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || f.requests.Load() != 0 || e.fault == nil || len(e.db.Plans) != 0 || e.runningCount() != 0 || e.reserved != 0 {
		t.Fatal("planning not stopped by storage failure")
	}
}
