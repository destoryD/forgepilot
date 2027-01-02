package pilot

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func TestAllowanceValidation(t *testing.T) {
	for _, bad := range []agent.Profile{
		{Concurrency: -1}, {Concurrency: 65}, {DailyUSD: -1}, {AttemptUSD: 1e9 + 1}, {AttemptUSD: math.Inf(1)}, {DailyUSD: math.NaN()},
	} {
		if bad.Validate() == nil {
			t.Error("accepted invalid limits", bad)
		}
	}
	if err := (agent.Profile{Concurrency: 64, DailyUSD: 1e9, AttemptUSD: 1e9}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]float64{
		{"main": math.NaN()}, {"reviewer": math.Inf(1)}, {"repair": -1}, {"specialist:7": 1}, {"operator": 0}, {"": 1},
	} {
		if validateRoleSpend(bad) == nil {
			t.Error("accepted invalid ledger", bad)
		}
	}
	e, _ := liveHarness(t)
	for _, patch := range []string{
		`{"model_concurrency":65}`,
		`{"model_concurrency":-1}`,
		`{"agents":{"main":{"max_concurrency":65}}}`,
		`{"agents":{"reviewer":{"attempt_usd":0.01}}}`,
		`{"agents":{"main":{"daily_usd":0.01}}}`,
		`{"agents":{"main":{"attempt_usd":0.1,"fallback":{"model":"backup"}}}}`,
	} {
		if err := e.UpdateSettings(policyPatch(t, e, patch)); err == nil {
			t.Error("underfunded or invalid limits accepted", patch)
		}
	}
}

func TestAllowanceAdmissionPersistsAndRollsOver(t *testing.T) {
	e, f := liveHarness(t)
	ctx := t.Context()
	applyPolicy(t, e, `{"agents":{"main":{"daily_usd":0.06,"attempt_usd":0.06}}}`)
	if err := e.Create("demo/checkout", "second", ""); err != nil {
		t.Fatal(err)
	}
	sub, job, ok := e.claim(ctx)
	if !ok || len(e.allowance.claims) != 1 {
		t.Fatal("first task not admitted")
	}
	if _, _, ok := e.claim(ctx); ok || len(e.allowance.claims) != 1 || e.db.Tasks[0].Attempt != 0 {
		t.Fatal("active hold did not prevent another admission")
	}
	e.work(ctx, sub, job)
	if e.db.RoleSpend["main"] != .0001 || e.db.RoleSpend["reviewer"] != .00005 || len(e.allowance.claims) > 0 || len(e.allowance.seats) > 0 {
		t.Fatal("incorrect charge or leaked seat", e.db.RoleSpend)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if restored.step(ctx) || len(f.requested) != 1 || restored.db.Tasks[0].Attempt != 0 {
		t.Fatal("restored daily allowance bypassed")
	}
	restored.db.Day = "1999-12-01"
	if !restored.step(ctx) || len(f.requested) != 2 || restored.db.RoleSpend["main"] != .0001 {
		t.Fatal("UTC rollover did not free capacity", restored.db.RoleSpend)
	}
}

func TestAllowanceRoleSlotConditionsAndLegacySpend(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[{"name":"First","enabled":true,"stage":"plan","when":"repair","daily_usd":0.06}]}}`)
	task := e.db.Tasks[0]
	e.db.Spent = .05 // global daily cost from an older state, no slot records
	if ok, slot := e.reserveRoles(task, e.cfg); !ok || slot != "" {
		t.Fatal("inactive condition blocked fresh task")
	}
	if _, ok := e.allowance.claims[task.ID]["First"]; ok {
		t.Fatal("inactive specialist reserved")
	}
	e.releaseRoles(task.ID)
	task.Feedback = "failed tests"
	if ok, slot := e.reserveRoles(task, e.cfg); ok || slot != "specialist:1" {
		t.Fatal("unknown historical charges discarded")
	}
	e.db.Spent = 0
	if ok, slot := e.reserveRoles(task, e.cfg); !ok || slot != "" {
		t.Fatal("funded role not admitted")
	}
	e.cfg.Team.Specialists[0].Name = "Renamed"
	e.settleRole(task.ID, CallRecord{Name: "First", Status: "ok", Cost: .03}, .05)
	e.releaseRoles(task.ID)
	e.db.Spent = .03
	if ok, slot := e.reserveRoles(task, e.cfg); e.db.RoleSpend["specialist:1"] != .03 || ok || slot != "specialist:1" {
		t.Fatal("renaming specialist reset its daily spend")
	}
}

func TestClaimDailyBlockIsolation(t *testing.T) {
	// claim scans the original Issue before the new manual task.
	pair := func(t *testing.T) (*Engine, *Task, *Task) {
		t.Helper()
		e, _ := liveHarness(t)
		first := e.db.Tasks[0]
		if err := e.Create(first.Repo, "next", ""); err != nil {
			t.Fatal(err)
		}
		e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .06}}
		e.db.Spent = .05
		return e, first, e.db.Tasks[0]
	}
	admit := func(t *testing.T, e *Engine, expected *Task, blocked int) Task {
		t.Helper()
		if got := e.AllowanceStatus().Blocked; got != blocked {
			t.Fatalf("blocked=%d want %d", got, blocked)
		}
		_, job, ok := e.claim(t.Context())
		if !ok || job.ID != expected.ID {
			t.Fatalf("claimed %q want %q", job.ID, expected.ID)
		}
		t.Cleanup(e.active[job.ID])
		return job
	}
	t.Run("new scan", func(t *testing.T) {
		e, first, next := pair(t)
		if _, _, ok := e.claim(t.Context()); ok || first.Attempt != 0 || next.Attempt != 0 || len(e.allowance.claims) != 0 {
			t.Fatal("daily rejection consumed an attempt or a hold")
		}
		e.cfg.Team.Main.DailyUSD = .12
		admit(t, e, first, 0)
	})
	t.Run("replay and binding", func(t *testing.T) {
		e, _, next := pair(t)
		e.db.Pending = map[string]forge.Publication{next.ID: {}}
		next.Number = 123
		if _, _, ok := e.claim(t.Context()); ok || next.Attempt != 0 {
			t.Fatal("unbound pull request admitted")
		}
		next.Number = 0
		job := admit(t, e, next, 1)
		if job.reservation != 0 || len(e.allowance.claims) != 0 {
			t.Fatal("journal replay reserved model budget")
		}
	})
	t.Run("existing hold", func(t *testing.T) {
		e, first, next := pair(t)
		e.cfg.Team.Main.DailyUSD = .2
		if ok, slot := e.reserveRoles(first, e.cfg); !ok || slot != "" {
			t.Fatal("could not seed existing hold")
		}
		if ok, slot := e.reserveRoles(first, e.cfg); ok || slot != "" {
			t.Fatal("duplicate hold reported as a daily rejection")
		}
		admit(t, e, next, 0)
	})
	t.Run("route", func(t *testing.T) {
		e, _, next := pair(t)
		e.cfg.Team.Main.DailyUSD = .12
		e.cfg.ModelRoutes = []ModelRoute{{Source: "issue", Main: &ModelTarget{Model: "routed", InputPrice: 2, OutputPrice: 2}}}
		admit(t, e, next, 1)
	})
	t.Run("repair", func(t *testing.T) {
		e, _, next := pair(t)
		e.cfg.Team.Repair.Enabled = true
		next.Feedback = "retry"
		admit(t, e, next, 1)
	})
	t.Run("repository policy error", func(t *testing.T) {
		e, first, next := pair(t)
		next.Repo = "demo/second"
		e.cfg.Repos = append(e.cfg.Repos, Repo{Name: next.Repo, Base: "main"})
		e.cfg.RepoPolicies = []RepoPolicy{{Repo: next.Repo, CodeTemplate: "missing"}}
		if _, _, ok := e.claim(t.Context()); ok || next.Status != "failed" || next.Error == "" || first.Status != "queued" {
			t.Fatal("a different repository's policy failure was masked", first.Status, next.Status)
		}
	})
	t.Run("review only", func(t *testing.T) {
		e, _, _ := failedReview(t)
		e.cfg.Team.Main.DailyUSD = .06
		enqueueReview(t, e)
		review := e.db.Tasks[0]
		if err := e.Create(review.Repo, "check writer first", ""); err != nil {
			t.Fatal(err)
		}
		e.db.Tasks[0], e.db.Tasks[1] = e.db.Tasks[1], e.db.Tasks[0]
		job := admit(t, e, review, 1)
		if job.reviewDraft == nil || e.allowance.claims[review.ID]["主 Agent"] != nil {
			t.Fatal("review-only claim lost its authorized draft or reserved a writer")
		}
	})
}

func TestAllowancePrimaryAndFailover(t *testing.T) {
	for _, over := range []bool{false, true} {
		e, _ := liveHarness(t)
		applyPolicy(t, e, `{"agents":{"main":{"attempt_usd":0.18,"daily_usd":0.18,"fallback":{"provider":"","model":"backup","input_per_million_usd":2,"output_per_million_usd":2}}}}`)
		sub, job, ok := e.claim(t.Context())
		if !ok {
			t.Fatal("claim")
		}
		writer := job.dispatch.route(false).writer
		if math.Abs(e.allowance.claims[job.ID][writer.name].remaining-.18) > 1e-12 {
			t.Fatal("fallback reserve must be included exactly once")
		}
		calls := 0
		err := e.invoke(sub, job, writer, func(Models) (agent.Usage, error) {
			calls++
			if calls == 1 {
				n := 100
				if over {
					n = 61000
				}
				return agent.Usage{Input: n}, context.DeadlineExceeded
			}
			return agent.Usage{Input: 10}, nil
		})
		if over {
			if err == nil || !strings.Contains(err.Error(), "预算") || calls != 1 || e.db.RoleSpend["main"] != .061 {
				t.Fatal("unfunded fallback was dispatched", err, calls, e.db.RoleSpend)
			}
		} else if err != nil || calls != 2 || math.Abs(e.db.RoleSpend["main"]-.00012) > 1e-12 {
			t.Fatal("fallback settlement mismatch", err, calls, e.db.RoleSpend)
		}
		if len(e.allowance.seats) != 0 || e.db.Spent != e.db.RoleSpend["main"] {
			t.Fatal("provider seats leaked or spend double counted")
		}
		e.active[job.ID]()
		e.releaseRoles(job.ID)
	}
}

func TestAllowanceConcurrencyAndCancellation(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Protocol = "gemini"
	applyPolicy(t, e, `{"model_concurrency":1,"agents":{"main":{"model":"models/test","max_concurrency":1,"fallback":{"model":"alternate"}},"reviewer":{"model":"test"}}}`)
	if err := e.Create("demo/checkout", "another", ""); err != nil {
		t.Fatal(err)
	}
	firstCtx, first, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("first claim")
	}
	secondCtx, second, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("second claim")
	}
	path := first.dispatch.route(false)
	release, err := e.acquireModel(firstCtx, first, path.writer)
	if err != nil {
		t.Fatal(err)
	}
	// The alternate provider slot is distinct, but this role is occupied.
	if _, err := e.waitModel(secondCtx, second, path.writer.fallback(), 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "并发") {
		t.Fatal("role gate", err)
	}
	// Different role, same normalized model ID.
	if _, err := e.waitModel(secondCtx, second, path.after[0], 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "并发") {
		t.Fatal("model gate", err)
	}
	other := path.after[0]
	other.profile.Model = "other"
	free, err := e.acquireModel(secondCtx, second, other)
	if err != nil {
		t.Fatal("independent request blocked", err)
	}
	free()
	canceled, stop := context.WithCancel(secondCtx)
	done := make(chan error, 1)
	go func() {
		done <- e.invoke(canceled, second, path.after[0], func(Models) (agent.Usage, error) {
			t.Error("cancelled waiter dispatched")
			return agent.Usage{Input: 100}, nil
		})
	}()
	waitForSeat := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			e.mu.Lock()
			waiting := e.allowance.changed != nil
			e.mu.Unlock()
			if waiting {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("waiter not registered")
	}
	waitForSeat()
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) || e.db.Spent != 0 || len(e.db.RoleSpend) != 0 {
		t.Fatal("cancelled wait billed", err)
	}
	go func() {
		unlock, err := e.acquireModel(secondCtx, second, path.after[0])
		if err == nil {
			unlock()
		}
		done <- err
	}()
	release()
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("release failed to wake waiter")
	}
	if len(e.allowance.seats) != 0 {
		t.Fatal("seat leak")
	}
}

func TestAllowancePaidShutdownConsumesAttempt(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"attempt_usd":0.06}}}`)
	ctx, stop := context.WithCancel(t.Context())
	sub, job, ok := e.claim(ctx)
	if !ok {
		t.Fatal("first claim")
	}
	if err := e.invoke(sub, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		return agent.Usage{Input: 100}, nil
	}); err != nil {
		t.Fatal(err)
	}
	stop()
	e.work(ctx, sub, job)
	if e.db.Tasks[0].Attempt != 1 || e.db.Tasks[0].Status != "queued" || len(e.allowance.claims) != 0 {
		t.Fatal("paid attempt was returned to queue without consuming its number")
	}
	if !e.step(t.Context()) || e.db.Tasks[0].Attempt != 2 {
		t.Fatal("requeued task cannot run with next attempt allowance")
	}
}

func TestAllowanceShutdownUsesAttemptCost(t *testing.T) {
	for _, tc := range []struct {
		name        string
		prior       int
		paid        bool
		wantAttempt int
		wantStatus  string
	}{
		{"tiny charge", 1, true, 2, "queued"},
		{"tiny charge on last attempt", 2, true, 3, "failed"},
		{"unbilled last attempt", 2, false, 2, "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"main":{"input_per_million_usd":20,"cache_read_per_million_usd":1e-12}}}`)
			shutdown := func(usage agent.Usage) {
				t.Helper()
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				sub, job, ok := e.claim(ctx)
				if !ok {
					t.Fatal("no task claimed")
				}
				if err := e.invoke(sub, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
					return usage, nil
				}); err != nil {
					t.Fatal(err)
				}
				stop()
				e.work(ctx, sub, job)
			}
			// Each previous dispatch actually settled a dollar. A subsequent
			// 100-token cache hit costs less than half an ulp of that total.
			for range tc.prior {
				shutdown(agent.Usage{Input: 50000})
			}
			job := e.db.Tasks[0]
			before := job.Cost
			if before != float64(tc.prior) || job.Attempt != tc.prior {
				t.Fatal("wrong prior charges", before, job.Attempt)
			}
			var usage agent.Usage
			if tc.paid {
				usage = agent.Usage{Input: 100, CacheRead: 100}
			}
			shutdown(usage)
			check := func(e *Engine) {
				t.Helper()
				current := e.find(job.ID)
				history := e.db.History[job.ID]
				last := history[len(history)-1]
				if last.Status != "interrupted" || last.Calls != 1 || last.Attempt != tc.prior+1 ||
					(last.Cost > 0) != tc.paid || last.Cost != current.Calls[len(current.Calls)-1].Cost ||
					current.Cost != before || len(e.db.Inflight) != 0 || e.reserved != 0 {
					t.Fatal("unexpected shutdown receipt or hold", last, current.Cost, e.reserved)
				}
				if current.Attempt != tc.wantAttempt || current.Status != tc.wantStatus {
					t.Fatalf("settled %g, lifetime %g: got attempt %d (%s), want %d (%s)",
						last.Cost, current.Cost, current.Attempt, current.Status, tc.wantAttempt, tc.wantStatus)
				}
			}
			check(e)
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			check(x)
			if tc.wantStatus == "failed" {
				if x.step(t.Context()) || len(f.requested) != 0 {
					t.Fatal("exhausted attempt was automatically replayed")
				}
			} else if !x.step(t.Context()) || x.find(job.ID).Attempt != tc.wantAttempt+1 || len(f.requested) != 1 {
				t.Fatal("next eligible attempt was not run exactly once")
			}
		})
	}
}
