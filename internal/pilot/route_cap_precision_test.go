package pilot

import (
	"context"
	"math"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

const exampleRouteCap = 0.296320

type precisionRouteModel struct {
	*recorder
	extraInput   int
	writerOutput int
	reviewKiB    []int
}

func (m *precisionRouteModel) Plan(context.Context, agent.Task) (agent.Plan, error) {
	return agent.Plan{Advice: "Inspect y.", Usage: agent.Usage{Input: 48*1024 + 2656, Output: 2048}}, nil
}

func (m *precisionRouteModel) Propose(ctx context.Context, task agent.Task) (agent.Proposal, error) {
	p, err := m.recorder.Propose(ctx, task)
	// Settle the writer at exactly its quote, or one input token ($0.000002)
	// above it, while the independent review is still fully reserved.
	p.Usage = agent.Usage{Input: 48*1024 + 2656 + m.extraInput, Output: m.writerOutput}
	return p, err
}

func (m *precisionRouteModel) Review(ctx context.Context, task agent.Task, p agent.Proposal) (agent.Review, error) {
	review, err := m.recorder.Review(ctx, task, p)
	// This fixture runs the primary reviewer first, then each specialist
	// serially. Leave no unused reservation to mask a late boundary error.
	inputKiB := m.reviewKiB[0]
	m.reviewKiB = m.reviewKiB[1:]
	review.Usage = agent.Usage{Input: inputKiB*1024 + 2656, Output: 1536}
	return review, err
}

func exampleRouteEngine(t *testing.T, capUSD float64, expensive bool) (*Engine, *precisionRouteModel) {
	t.Helper()
	return openPrecisionEngine(t, exampleRouteConfig(t, capUSD, expensive))
}

func exampleRouteConfig(t *testing.T, capUSD float64, expensive bool) Config {
	t.Helper()
	// Pin the example's prices and context limits, with a 4096-token writer.
	// The standalone test binary also runs without a source checkout.
	cfg := Defaults()
	cfg.Mode, cfg.Data, cfg.Approval = "live", t.TempDir(), true
	cfg.Model, cfg.Reviewer, cfg.Endpoint = "writer-a", "reviewer", "https://example.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 2, 10
	cfg.Repos = []Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "demo", Command: []string{"check"}}}
	cfg.Team = &AgentTeam{
		Main:     agent.Profile{MaxTokens: 4096, ContextKiB: 48},
		Reviewer: agent.Profile{MaxTokens: 1536, ContextKiB: 64},
	}
	target := &ModelTarget{Model: "writer-b"}
	if expensive {
		target.InputPrice = 3
	}
	cfg.ModelRoutes = []ModelRoute{{Source: "manual", Main: target, MaxAttemptUSD: capUSD}}
	return cfg
}

func openPrecisionEngine(t *testing.T, cfg Config) (*Engine, *precisionRouteModel) {
	t.Helper()
	m := &precisionRouteModel{recorder: &recorder{}, writerOutput: cfg.Team.Main.MaxTokens}
	for _, r := range cfg.route(false).after {
		m.reviewKiB = append(m.reviewKiB, r.profile.ContextKiB)
	}
	e, err := Open(cfg, m, m, func(context.Context, string, []string, map[string]string) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if err := e.Create(cfg.Repos[0].Name, "fix y", ""); err != nil {
		t.Fatal(err)
	}
	return e, m
}

func TestRouteCapPrecisionSelection(t *testing.T) {
	for _, tc := range []struct {
		name               string
		capUSD             float64
		expensive, blocked bool
		route, matched     int
	}{
		{"equal", exampleRouteCap, false, false, 1, 0},
		{"lower", 0.296319, false, true, 0, 1},
		{"higher", 0.296321, false, false, 1, 0},
		{"default-at-limit", exampleRouteCap, true, false, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, m := exampleRouteEngine(t, tc.capUSD, tc.expensive)
			task := e.db.Tasks[0]
			path := e.cfg.route(false)
			writer, review := path.writer.estimate(), path.after[0].estimate()
			t.Logf("writer=%g review=%g total=%.17g limit=%.17g", writer, review, writer+review, tc.capUSD)
			if writer != 0.144576 || review != 0.151744 {
				t.Fatal("unexpected example rates")
			}
			check := func(where string, q TaskEstimate) {
				if q.Blocked != tc.blocked || q.Route != tc.route || q.MatchedRoute != tc.matched ||
					q.MaxAttemptUSD != tc.capUSD || math.Abs(q.AttemptUSD-exampleRouteCap) > 1e-15 ||
					tc.capUSD == exampleRouteCap && q.AttemptUSD != tc.capUSD || !q.validReceipt() {
					t.Errorf("%s: unexpected selection or unusable receipt: %+v", where, q)
				}
			}
			check("queue", e.cfg.routeEstimates().forTask(task, false))
			preview, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: e.revision(), Repo: task.Repo, Source: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			check("first", preview.First.TaskEstimate)
			check("repair", preview.Repair.TaskEstimate)
			wantModel := "writer-b"
			if tc.route == 0 {
				wantModel = e.cfg.Model
			}
			if preview.Route != tc.route || len(preview.First.Waves) == 0 || len(preview.First.Waves[0].Roles) == 0 ||
				preview.First.Waves[0].Roles[0].Model != wantModel || preview.First.Reserved != preview.First.AttemptUSD ||
				preview.Repair.Reserved != preview.Repair.AttemptUSD {
				t.Error("workflow selected wrong writer or reservation")
			}
			if tc.blocked {
				if e.step(t.Context()) || task.Attempt != 0 || e.reserved != 0 || len(m.requested) != 0 {
					t.Fatal("over-limit job consumed resources")
				}
				return
			}
			sub, job, ok := e.claim(t.Context())
			if !ok {
				t.Fatal("eligible route was not claimed")
			}
			if job.routeCap != tc.capUSD || e.exceedsRouteCap(job) || job.dispatch.route(false).writer.profile.Model != wantModel {
				t.Error("worker did not inherit the selected route and limit")
			}
			e.work(t.Context(), sub, job)
			if task.Status != "awaiting_approval" || len(task.Calls) != 2 || task.Calls[0].Model != wantModel ||
				task.Calls[0].Cost != writer || len(m.publications) != 0 || e.reserved != 0 {
				t.Fatal("writer and reviewer did not complete at limit", task.Status, task.Error)
			}
		})
	}
}

func TestDailyBudgetConfigPrecision(t *testing.T) {
	// The default team alone exceeds the decimal quote by one binary64 step.
	// No route cap is present to normalize the amount before validation.
	for _, scope := range []string{"global", "repo"} {
		t.Run(scope, func(t *testing.T) {
			cfg := exampleRouteConfig(t, 0, false)
			cfg.ModelRoutes = nil
			quote := cfg.reservation()
			if quote != math.Nextafter(exampleRouteCap, math.Inf(1)) || cfg.routeEstimates().forRepo(cfg.Repos[0].Name) != quote {
				t.Fatalf("unexpected reservation %.17g", quote)
			}
			limit, message := &cfg.Budget, "daily_usd"
			if scope == "repo" {
				limit, message = &cfg.Repos[0].DailyUSD, "仓库 demo/checkout 的每日预算不足"
			}
			check := func(amount float64, blocked bool) {
				t.Helper()
				*limit = amount
				err := cfg.Validate()
				if (err != nil) != blocked || err != nil && !strings.Contains(err.Error(), message) {
					t.Errorf("quote %.17g limit %.17g blocked=%v, got %v", cfg.reservation(), amount, blocked, err)
				}
				if scope == "repo" && amount == .296319 && err != nil && !strings.Contains(err.Error(), "至少 $0.29632）") {
					t.Errorf("suggested budget exceeds the decimal quote: %v", err)
				}
			}
			check(exampleRouteCap, false)
			second := math.Nextafter(exampleRouteCap, 0)
			check(second, false)
			check(math.Nextafter(second, 0), true)
			check(.296319, true)
			*limit = exampleRouteCap
			e, model := openPrecisionEngine(t, cfg)
			if !e.step(t.Context()) {
				t.Fatal("exactly funded default team did not run")
			}
			task := e.db.Tasks[0]
			if task.Status != "awaiting_approval" || len(task.Calls) != 2 || len(model.publications) != 0 ||
				e.reserved != 0 || exceedsCostCeiling(e.db.Spent, exampleRouteCap) || e.db.Spent < exampleRouteCap {
				t.Fatal("daily quote and worker disagree", task.Status, task.Error, e.db.Spent)
			}
			if err := e.Create(task.Repo, "different task", ""); err != nil || e.step(t.Context()) {
				t.Fatal("depleted daily budget admitted another task", err)
			}
			cfg.Team.Main.MaxTokens++
			check(exampleRouteCap, true)
		})
	}
}

func TestRouteCapPrecisionRuntime(t *testing.T) {
	e, _ := exampleRouteEngine(t, exampleRouteCap, false)
	// Build the worker's holds directly so a quote regression cannot hide
	// a second strict comparison just before starting the model.
	e.mu.Lock()
	defer e.mu.Unlock()
	cfg := e.cfg.withModelRoute(1)
	job := *e.db.Tasks[0]
	job.dispatch, job.routeCap = &cfg, exampleRouteCap
	if ok, _ := e.reserveRoles(&job, cfg); !ok {
		t.Fatal("missing role holds")
	}
	defer e.releaseRoles(job.ID)
	if e.exceedsRouteCap(job) {
		t.Error("initial reservation rejected at the mathematical limit")
	}
	writer := cfg.route(false).writer
	e.settleRole(job.ID, CallRecord{Name: writer.name, Status: "ok", Cost: writer.estimate()}, writer.estimate())
	if e.exceedsRouteCap(job) {
		t.Error("exact writer settlement prevented independent review")
	}
	job.routeCap = 0.296319
	if !e.exceedsRouteCap(job) {
		t.Fatal("one microdollar of real excess was ignored")
	}
}

func TestRouteCapPrecisionSettledOverage(t *testing.T) {
	e, m := exampleRouteEngine(t, exampleRouteCap, false)
	m.extraInput = 1
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "failed" || !strings.Contains(task.Error, errRouteCap.Error()) ||
		len(task.Calls) != 1 || task.Cost != 0.144578 || e.db.Spent != task.Cost || e.reserved != 0 ||
		e.step(t.Context()) || len(m.requested) != 1 || len(m.publications) != 0 {
		t.Fatal("unexpected work after writer overage", task.Status, task.Error, task.Cost)
	}
}

func TestRouteCapPrecisionBoundary(t *testing.T) {
	// Both full dispatch and separately purchased review go through the
	// same comparison. Exercise either side of the boundary on both routes.
	for _, limit := range []float64{exampleRouteCap, exampleRouteCap / 1024, 1} {
		amount := limit
		for steps := 0; steps <= 3; steps++ {
			for _, fallback := range []bool{false, true} {
				price := routeEstimate{first: amount, repair: amount, reviewFirst: amount, reviewRepair: amount}
				rule := price
				if fallback {
					rule = routeEstimate{first: 2, repair: 2, reviewFirst: 2, reviewRepair: 2}
				}
				rule.cap = limit
				table := routeEstimates{
					matches: map[routeCondition]int{{"", "manual", ""}: 1},
					prices:  []routeEstimate{price, rule},
					precise: []routeEstimate{price, rule},
				}
				blocked := steps > 2
				want := limit
				if blocked {
					want = amount
				}
				for _, repair := range []bool{false, true} {
					for _, review := range []bool{false, true} {
						got := table.selectStage("example/app", "manual", "standard", repair, review)
						if got.Blocked != blocked || got.AttemptUSD != want || (got.Route == 0) != (fallback || blocked) || !got.validReceipt() {
							t.Fatalf("limit=%g, steps=%d, fallback=%v, repair=%v, review=%v: %+v", limit, steps, fallback, repair, review, got)
						}
					}
				}
			}
			amount = math.Nextafter(amount, math.Inf(1))
		}
	}
}

func TestRouteCapPrecisionLegacyReceipt(t *testing.T) {
	// Old releases marked the default group blocked on this one-ULP gap.
	// Reopening a receipt must preserve that historical decision.
	old := TaskEstimate{AttemptUSD: 0.29632000000000003, MaxAttemptUSD: exampleRouteCap, Complexity: "simple", MatchedRoute: 1, Blocked: true}
	if !old.validReceipt() {
		t.Fatal("legacy advisory quote rejected")
	}
}

func TestRouteCapPrecisionDailyBudget(t *testing.T) {
	for _, scope := range []string{"global", "repository"} {
		config := func(t *testing.T, daily float64) Config {
			cfg := exampleRouteConfig(t, exampleRouteCap, false)
			cfg.Team.Main.InputPrice = 1
			cfg.ModelRoutes[0].Main.InputPrice = 2
			if scope == "global" {
				cfg.Budget = daily
			} else {
				cfg.Repos[0].DailyUSD = daily
			}
			return cfg
		}
		t.Run(scope+"/fixed", func(t *testing.T) {
			// A legacy deployment covered its default group but not the
			// newly admissible rule. It must still validate and restart.
			cfg := config(t, .25)
			// If the rule was already admissible, the fixed daily budget
			// is genuinely too low and validation must still reject it.
			cfg.ModelRoutes[0].MaxAttemptUSD = .296321
			if cfg.Validate() == nil {
				t.Fatal("accepted underfunded rule away from the precision boundary")
			}
			cfg.ModelRoutes[0].MaxAttemptUSD = exampleRouteCap
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			e, _ := openPrecisionEngine(t, cfg)
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			task := x.db.Tasks[0]
			check := func(q TaskEstimate) {
				if q.Blocked || q.Route != 0 || q.MatchedRoute != 1 || q.MaxAttemptUSD != exampleRouteCap || math.Abs(q.AttemptUSD-.244512) > 1e-15 || !q.validReceipt() {
					t.Errorf("default group not preserved: %+v", q)
				}
			}
			check(routeSnapshot(t, x, task.ID))
			p, err := x.PreviewWorkflow(WorkflowPreviewRequest{Revision: x.revision(), Repo: task.Repo, Source: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			check(p.First.TaskEstimate)
			check(p.Repair.TaskEstimate)
			if !x.step(t.Context()) || task.Status != "awaiting_approval" || len(task.Calls) != 2 || task.Calls[0].Model != "writer-a" || x.reserved != 0 {
				t.Fatal("default group did not run after restart", task.Status, task.Error)
			}
		})
		t.Run(scope+"/remaining", func(t *testing.T) {
			e, m := openPrecisionEngine(t, config(t, .5))
			task := e.db.Tasks[0]
			e.db.Spent = .25
			e.db.RepoSpend = map[string]float64{task.Repo: .25}
			q := routeSnapshot(t, e, task.ID)
			if q.Blocked || q.Route != 1 || q.AttemptUSD != exampleRouteCap || e.step(t.Context()) || task.Attempt != 0 || len(m.requested) != 0 {
				t.Fatalf("spent balance changed the chosen route or charged a model: %+v", q)
			}
			e.db.Day = "2000-01-01"
			if !e.step(t.Context()) || task.Status != "awaiting_approval" || len(task.Calls) != 2 || task.Calls[0].Model != "writer-b" || e.reserved != 0 {
				t.Fatal("rule did not run after day rollover", task.Status, task.Error)
			}
		})
	}
}

func configurePrecisionTeam(cfg Config, specialistKiB int, names ...string) Config {
	cfg.Team.Main.MaxTokens = 8192
	cfg.Team.Planner = OptionalAgent{Enabled: true, Profile: agent.Profile{MaxTokens: 2048, ContextKiB: 48}}
	for _, name := range names {
		cfg.Team.Specialists = append(cfg.Team.Specialists, Specialist{Name: name, Stage: "review", OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{ContextKiB: specialistKiB}}})
	}
	return cfg
}

func TestRouteCapPrecisionManyRoles(t *testing.T) {
	const capUSD = .892416
	cfg := configurePrecisionTeam(exampleRouteConfig(t, capUSD, false), 32, "A", "B", "C", "D", "E")
	var raw float64
	for _, r := range cfg.withModelRoute(1).attemptRoles(cfg.Repos[0].Name, "manual", false) {
		raw += r.estimate()
	}
	t.Logf("sequential sum=%.17g cap=%.17g difference=%d ULP", raw, capUSD, math.Float64bits(raw)-math.Float64bits(capUSD))
	cfg.ModelRoutes[0].MaxAttemptUSD = .892415
	if q := cfg.routeEstimates().selectRoute(cfg.Repos[0].Name, "manual", "simple", false); !q.Blocked || !q.validReceipt() {
		t.Errorf("real excess ignored: %+v", q)
	}
	cfg.ModelRoutes[0].MaxAttemptUSD = capUSD
	e, _ := openPrecisionEngine(t, cfg)
	task := e.db.Tasks[0]
	if q := routeSnapshot(t, e, task.ID); q.Blocked || q.Route != 1 || q.AttemptUSD != capUSD || !q.validReceipt() {
		t.Errorf("incorrect eight-role quote: %+v", q)
	}
	p, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: e.revision(), Repo: task.Repo, Source: "manual"})
	if err != nil || p.First.Route != 1 || p.First.Reserved != capUSD || p.Repair.Route != 1 || p.Repair.Reserved != capUSD {
		t.Error("incorrect eight-role workflow reservation", err, p.First.TaskEstimate, p.Repair.TaskEstimate)
	}
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("eight-role dispatch blocked")
	}
	if e.exceedsRouteCap(job) {
		t.Error("initial eight-role hold rejected")
	}
	e.work(t.Context(), sub, job)
	if task.Status != "awaiting_approval" || len(task.Calls) != 8 || task.Calls[1].Model != "writer-b" || e.reserved != 0 {
		t.Fatal("eight-role job stopped before all reviews", task.Status, task.Error, len(task.Calls))
	}
	for i, want := range []float64{.124096, .185536, .151744, .086208, .086208, .086208, .086208, .086208} {
		if got := task.Calls[i]; got.Status != "ok" || got.Cost != want {
			t.Errorf("unexpected call %d: status=%s cost=%g, want %g", i, got.Status, got.Cost, want)
		}
	}
}

func TestRouteCapPrecisionLegacyQuote(t *testing.T) {
	// A user copied this pre-upgrade manual quote into max_attempt_usd.
	// Here the sequential sum rounds down, three ULP below the compensated sum.
	const capUSD = .43023999999999984
	cfg := configurePrecisionTeam(exampleRouteConfig(t, capUSD, false), 8, "A", "B", "C", "D")
	cfg.InputPrice, cfg.OutputPrice = 1, 12
	e, m := openPrecisionEngine(t, cfg)
	task := e.db.Tasks[0]
	if q := routeSnapshot(t, e, task.ID); q.Blocked || q.Route != 1 || q.AttemptUSD != capUSD || !q.validReceipt() {
		t.Fatalf("legacy quote no longer admitted: %+v", q)
	}
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("legacy quote could not be claimed")
	}
	if e.exceedsRouteCap(job) {
		t.Error("worker rejected the original quote before any model call")
	}
	e.work(t.Context(), sub, job)
	if task.Status != "awaiting_approval" || len(m.requested) != 1 || len(task.Calls) != 7 || task.Calls[1].Model != "writer-b" || e.reserved != 0 {
		t.Fatal("legacy quote stopped mid-dispatch", task.Status, task.Error, len(task.Calls))
	}
}

func TestRouteCapPrecisionConcurrentReservations(t *testing.T) {
	const quote, daily = .892416, 11 * .892416
	cfg := configurePrecisionTeam(exampleRouteConfig(t, quote, false), 32, "A", "B", "C", "D", "E")
	cfg.Workers, cfg.PRs = 11, 11
	cfg.Budget, cfg.Repos[0].DailyUSD = daily, daily
	e, _ := openPrecisionEngine(t, cfg)
	repo := cfg.Repos[0].Name
	for _, suffix := range "abcdefghij" {
		if err := e.Create(repo, "fix "+string(suffix), ""); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 11 {
		if i == 10 {
			e.cfg.Budget = daily - .000001
			if _, _, ok := e.claim(t.Context()); ok {
				t.Fatal("admitted a real global overage")
			}
			e.cfg.Budget = daily
		}
		_, job, ok := e.claim(t.Context())
		if !ok {
			t.Fatalf("claim %d rejected: global=%.17g repo=%.17g", i+1, e.reserved, e.currentRepoLoad()[repo].Reserved)
		}
		t.Cleanup(e.active[job.ID])
		if job.reservation != quote || job.routeCap != quote {
			t.Fatal("wrong reservation", job.reservation, job.routeCap)
		}
	}
	if held := e.currentRepoLoad()[repo].Reserved; held != e.reserved || e.reserved != daily {
		t.Fatalf("inconsistent holds: global=%.17g repo=%.17g daily=%.17g", e.reserved, held, daily)
	}
}
