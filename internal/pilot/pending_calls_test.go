package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func pendingDetail(t *testing.T, e *Engine, id, previous string, n, settled int) (TaskView, []pendingCall) {
	t.Helper()
	var result struct {
		Pending []pendingCall `json:"pending_calls"`
		Calls   []CallRecord  `json:"agent_calls"`
	}
	before, tag := digest(e.db), e.revisionPulse.tag
	v, err := e.TaskDetail(AdminEntry(), id, previous)
	if err != nil || v.ETag == previous || json.Unmarshal(v.Body, &result) != nil ||
		len(result.Pending) != n || len(result.Calls) != settled || (n > 0) != bytes.Contains(v.Body, []byte(`"pending_calls"`)) {
		t.Fatalf("pending=%d settled=%d, want %d/%d, error %v", len(result.Pending), len(result.Calls), n, settled, err)
	}
	same, err := e.TaskDetail(AdminEntry(), id, v.ETag)
	if err != nil || same.ETag != v.ETag || len(same.Body) != 0 || before != digest(e.db) || tag != e.revisionPulse.tag {
		t.Fatal("detail modified state or invalidated a stable ETag", err)
	}
	requirePrivate(t, json.RawMessage(v.Body), "inflight_calls", "attempt_started_at", `"slot"`, "dispatch_plan")
	return v, result.Pending
}

func TestPendingCallsParallelSettlementAndRecovery(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true,"model":"design"},"specialists":[
		{"name":"Index","stage":"plan","enabled":true,"model":"index","parallel":true}]}}`)
	parent, job := callJob(t, e)
	roles := job.dispatch.route(false).before
	first, _ := pendingDetail(t, e, job.ID, "", 0, 0)
	ctx, stop := context.WithTimeout(parent, 10*time.Second)
	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var result error
	go func() {
		defer close(done)
		result = e.invoke(ctx, job, roles[0], func(Models) (agent.Usage, error) {
			close(ready)
			select {
			case <-release:
				return agent.Usage{Input: 50}, nil
			case <-ctx.Done():
				return agent.Usage{}, ctx.Err()
			}
		})
	}()
	defer func() { stop(); <-done }()
	select {
	case <-ready:
	case <-done:
		t.Fatal("first registration failed", result)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var both TaskView
	err := e.invoke(ctx, job, roles[1], func(Models) (agent.Usage, error) {
		var calls []pendingCall
		both, calls = pendingDetail(t, e, job.ID, first.ETag, 2, 0)
		for i, c := range calls {
			if c.Attempt != job.Attempt || c.Stage != "plan" || c.Name != roles[i].name || c.Provider != "default" ||
				c.Model != roles[i].profile.Model || c.Fallback || c.Estimate != roles[i].callEstimate() || !c.Started.Equal(e.db.Inflight[i].Started) {
				t.Fatal("wrong registration", c)
			}
		}
		return agent.Usage{Input: 100}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Removing the live roles must not rewrite the captured dispatch.
	applyPolicy(t, e, `{"agents":{}}`)
	partial, calls := pendingDetail(t, e, job.ID, both.ETag, 1, 1)
	history, ok := e.AttemptViews(job.ID)
	if !ok || len(history) != 1 || len(history[0].AgentCalls) != 1 || history[0].AgentCalls[0].Name != "Index" ||
		calls[0].Model != "design" || history[0].CallsIncomplete || history[0].Cost != e.db.Spent {
		t.Fatal("partial settlement mixed registration and charges")
	}
	requirePrivate(t, history, "pending_calls", "estimate_usd", "inflight_calls")
	for _, view := range []string{"summary", "full", "report"} {
		out, err := e.StateView(AdminEntry(), view, "")
		if err != nil || bytes.Contains(out.Body, []byte(`"pending_calls"`)) {
			t.Fatal("registration appeared in bulk state", view, err)
		}
	}
	snapshot := callSnapshot(t, e)
	requirePrivate(t, json.RawMessage(snapshot), "pending_calls")
	close(release)
	<-done
	if result != nil {
		t.Fatal(result)
	}
	pendingDetail(t, e, job.ID, partial.ETag, 0, 2)
	x, _ := bootCallSnapshot(t, e, snapshot)
	pendingDetail(t, x, job.ID, partial.ETag, 0, 2)
	recovered := x.find(job.ID)
	if recovered.Status != "failed" || !recovered.Calls[1].Estimated || recovered.Calls[1].Cost != calls[0].Estimate || x.step(t.Context()) {
		t.Fatal("pending registration survived recovery or was sent again")
	}
}

func TestPendingCallsReviewFallback(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	ctx, job := callJob(t, e)
	if err := e.stage(ctx, job.ID, "reviewing", "test review", nil, ""); err != nil {
		t.Fatal(err)
	}
	reviewer := job.dispatch.route(false).after[0]
	tag := ""
	n := 0
	err := e.invoke(ctx, job, reviewer, func(Models) (agent.Usage, error) {
		v, calls := pendingDetail(t, e, job.ID, tag, 1, len(job.Calls)+n)
		tag = v.ETag
		c := calls[0]
		if c.Attempt != 2 || c.Stage != "review" || c.Fallback != (n == 1) || c.Name != reviewer.name || c.Estimate >= reviewer.estimate() {
			t.Fatal("primary and fallback were mixed", c)
		}
		n++
		if n == 1 {
			if c.Model != "review" || c.Estimate != reviewer.callEstimate() {
				t.Fatal("wrong primary")
			}
			return agent.Usage{}, context.DeadlineExceeded
		}
		if c.Model != "fallback" || c.Estimate != reviewer.fallback().callEstimate() {
			t.Fatal("wrong backup")
		}
		return agent.Usage{Output: 10}, nil
	})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	pendingDetail(t, e, job.ID, tag, 0, len(job.Calls)+2)
}

func TestPendingCallsPrivacyAndConflicts(t *testing.T) {
	e, _ := liveHarness(t)
	e.SetProviderKeys(map[string]string{"partner": "opaque-private-credential"})
	ctx, job := callJob(t, e)
	id := job.ID
	err := e.invoke(ctx, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		v, _ := pendingDetail(t, e, id, "", 1, 0)
		for _, actor := range []AccessEntry{
			{ID: "root", Role: "admin", Scope: "all", sessionID: "expired"},
			{ID: "root", Role: "admin", Scope: "selected", Repositories: []string{job.Repo}},
			{Role: "operator", Scope: "all"}, {Role: "viewer", Scope: "all"}, {Role: "approver", Scope: "all"},
		} {
			view, err := e.TaskDetail(actor, id, v.ETag)
			if err != nil || len(view.Body) == 0 || bytes.Contains(view.Body, []byte(`"pending_calls"`)) {
				t.Fatal("admin representation reused for another actor", actor.Role, err)
			}
		}
		task, a := e.find(id), e.openAttempt(id)
		registered := e.db.Inflight[0]
		for reason, mutate := range map[string]func(*callIntent){
			"attempt":     func(c *callIntent) { c.Attempt++ },
			"old start":   func(c *callIntent) { c.AttemptStarted = c.AttemptStarted.Add(-time.Second) },
			"duplicate":   func(c *callIntent) { e.db.Inflight = append(e.db.Inflight, *c) },
			"repo":        func(c *callIntent) { c.Repo = "another/repo" },
			"forged":      func(c *callIntent) { c.Fallback = true },
			"wrong slot":  func(c *callIntent) { c.Slot = "repair" },
			"credential":  func(c *callIntent) { c.Model = "copy-opaque-private-credential" },
			"sensitive":   func(c *callIntent) { c.Model = "token=hidden" },
			"URL":         func(c *callIntent) { c.Model = "https://private.invalid" },
			"blank":       func(c *callIntent) { c.Model = "\u200b" },
			"direction":   func(c *callIntent) { c.Model = "a\u202eb" },
			"disabled":    func(*callIntent) { e.cfg.Disabled = []string{job.Repo} },
			"demo":        func(*callIntent) { e.db.Mode = "demo" },
			"hidden":      func(*callIntent) { a.Hidden = true },
			"hidden path": func(*callIntent) { task.Files = []string{"private/hidden.go"} },
			"old patch":   func(*callIntent) { a.Files = []string{"private/other.go"} },
			"private":     func(*callIntent) { task.Description = "password=private" },
			"cancelled":   func(*callIntent) { task.Status = "cancelled" },
			"unverified":  func(*callIntent) { a.Calls = 1 },
			"settled": func(c *callIntent) {
				e.appendCall(task, CallRecord{Time: c.Started, Attempt: c.Attempt, Name: c.Name, Stage: c.Stage, Status: "ok"})
			},
		} {
			t.Run(reason, func(t *testing.T) {
				original, history := *task, *a
				defer func() {
					*task, *a = original, history
					e.db.Mode, e.cfg.Disabled = "live", nil
					e.db.Inflight = []callIntent{registered}
				}()
				mutate(&e.db.Inflight[0])
				view, err := e.TaskDetail(AdminEntry(), id, v.ETag)
				if err != nil || len(view.Body) == 0 || bytes.Contains(view.Body, []byte(`"pending_calls"`)) {
					t.Fatal("invalid pending projection", err)
				}
			})
		}
		// An unconfirmed response may wait at a parallel barrier. Its
		// counters and diagnostics must never appear before settlement.
		e.db.Inflight[0].incomplete = &CallRecord{Model: "private-response", Cost: 93}
		unchanged, err := e.TaskDetail(AdminEntry(), id, v.ETag)
		e.db.Inflight[0] = registered
		if err != nil || unchanged.ETag != v.ETag || len(unchanged.Body) != 0 {
			t.Fatal("private intermediate result changed the representation", err)
		}
		return agent.Usage{Input: 10}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPendingCallsIsolateWorkers(t *testing.T) {
	e, _ := liveHarness(t)
	if err := e.Create("demo/checkout", "second task", ""); err != nil {
		t.Fatal(err)
	}
	ctx, first := callJob(t, e)
	applyPolicy(t, e, `{"agents":{"main":{"model":"second"}}}`)
	other, second := callJob(t, e)
	err := e.invoke(ctx, first, first.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		err := e.invoke(other, second, second.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
			_, a := pendingDetail(t, e, first.ID, "", 1, 0)
			_, b := pendingDetail(t, e, second.ID, "", 1, 0)
			if a[0].Model != "test" || b[0].Model != "second" {
				t.Fatal("another worker changed the registered model")
			}
			both := slices.Clone(e.db.Inflight)
			e.db.Inflight[1].Model = "token=private"
			pendingDetail(t, e, first.ID, "", 1, 0)
			pendingDetail(t, e, second.ID, "", 0, 0)
			e.db.Inflight = both
			return agent.Usage{Input: 100}, nil
		})
		return agent.Usage{Input: 100}, err
	})
	if err != nil {
		t.Fatal(err)
	}
}
