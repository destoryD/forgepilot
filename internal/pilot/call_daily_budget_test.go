package pilot

import (
	"context"
	"math"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func setCallDailyLimit(cfg *Config, scope string, limit float64) {
	if scope == "global" {
		cfg.Budget = limit
	} else {
		cfg.Budget, cfg.Repos[0].DailyUSD = 2*limit, limit
	}
}

func TestCallDailyBudgetRecheck(t *testing.T) {
	for _, scope := range []string{"global", "repo"} {
		for _, tc := range []struct {
			name        string
			writerPrice float64
			extraInput  int
			allowed     bool
		}{
			{"exact", 1, 0, true},
			{"one-microdollar-over", 1, 1, false},
			{"small-positive-over", 1e-8, 1, false},
		} {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				cfg := exampleRouteConfig(t, 0, false)
				cfg.ModelRoutes, cfg.Retries = nil, 0
				cfg.InputPrice, cfg.OutputPrice = 1, 1
				cfg.Team.Main.MaxTokens, cfg.Team.Main.InputPrice = 8192, tc.writerPrice
				quote := cfg.reservation()
				limit := quote
				if tc.writerPrice == 1 {
					// At this scale a 1e-12 relative tolerance would let
					// the reviewer start even one microdollar over budget.
					limit = 1_000_000
				}
				setCallDailyLimit(&cfg, scope, limit)
				e, model := openPrecisionEngine(t, cfg)
				e.dayAt(now().AddDate(0, 0, 1))
				job := e.db.Tasks[0]
				e.bookSpend(job.Repo, limit-quote)
				model.extraInput = tc.extraInput
				// The test stage runs between the real writer settlement
				// and review. Its only outstanding hold must be the review.
				var spent, reserved float64
				e.test = func(context.Context, string, []string, map[string]string) (string, error) {
					spent, reserved = e.db.Spent, e.reserved
					load := e.currentRepoLoad()[job.Repo]
					if reserved != .069728 || load.Reserved != reserved || load.Spent != spent ||
						e.allowance.claims[job.ID]["主 Agent"].remaining != 0 {
						t.Fatal("stale or duplicate hold", spent, reserved, load)
					}
					return "", nil
				}
				if !e.step(t.Context()) || reserved == 0 || len(model.requested) != 1 || len(model.publications) != 0 ||
					len(e.db.Inflight) != 0 || len(e.allowance.claims) != 0 || e.reserved != 0 {
					t.Fatal("unexpected execution or leaked hold", job.Status, job.Error)
				}
				if canReserveDaily(spent, reserved, limit) != tc.allowed {
					t.Fatal("wrong test boundary", spent, reserved, limit)
				}
				if tc.allowed {
					if job.Status != "awaiting_approval" || len(job.Calls) != 2 || len(model.reviewKiB) != 0 {
						t.Fatal("exactly funded review failed", job.Status, job.Error)
					}
					return
				}
				want := map[string]string{"global": "全局每日预算", "repo": "仓库每日预算"}[scope]
				if job.Status != "failed" || len(job.Calls) != 1 || len(model.reviewKiB) != 1 || !strings.Contains(job.Error, want) ||
					e.db.Spent != spent || e.db.RepoSpend[job.Repo] != spent || e.db.RoleSpend["reviewer"] != 0 {
					t.Fatalf("spent=%.17g reserved=%.17g total=%.17g limit=%.17g calls=%d status=%s error=%s",
						spent, reserved, spent+reserved, limit, len(job.Calls), job.Status, job.Error)
				}
			})
		}
	}
}

func TestCallDailyBudgetRoundedHolds(t *testing.T) {
	for _, scope := range []string{"global", "repo"} {
		t.Run(scope+"/legacy", func(t *testing.T) {
			const quote = .43023999999999984
			cfg := configurePrecisionTeam(exampleRouteConfig(t, quote, false), 8, "A", "B", "C", "D")
			cfg.InputPrice, cfg.OutputPrice = 1, 12
			setCallDailyLimit(&cfg, scope, quote)
			e, _ := openPrecisionEngine(t, cfg)
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(job.Calls) != 7 || e.reserved != 0 {
				t.Fatal("accepted sequential quote lost during settlement", job.Status, job.Error, len(job.Calls))
			}
		})
		t.Run(scope+"/two-ulp", func(t *testing.T) {
			cfg := exampleRouteConfig(t, 0, false)
			limit := math.Nextafter(math.Nextafter(cfg.reservation(), 0), 0)
			setCallDailyLimit(&cfg, scope, limit)
			e, _ := openPrecisionEngine(t, cfg)
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(job.Calls) != 2 || e.reserved != 0 {
				t.Fatal("permitted rounding rejected", job.Status, job.Error, len(job.Calls))
			}
		})
		t.Run(scope+"/compensated", func(t *testing.T) {
			const quote = .892416
			cfg := configurePrecisionTeam(exampleRouteConfig(t, quote, false), 32, "A", "B", "C", "D", "E")
			// The uncapped default team rounds three ULP above the route
			// quote, so the smallest legal deployment limit is one ULP up.
			setCallDailyLimit(&cfg, scope, math.Nextafter(quote, 1))
			e, _ := openPrecisionEngine(t, cfg)
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || job.Status != "awaiting_approval" || len(job.Calls) != 8 || e.reserved != 0 {
				t.Fatal("compensated quote lost during settlement", job.Status, job.Error, len(job.Calls))
			}
		})
	}
}

func TestCallDailyBudgetTinyReview(t *testing.T) {
	for _, scope := range []string{"global", "repo"} {
		for _, tc := range []struct {
			name  string
			limit float64
			calls int
		}{
			{"depleted", .06, 1},
			{"room", math.Nextafter(.06, 1), 2},
		} {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				cfg := exampleRouteConfig(t, 0, false)
				cfg.ModelRoutes, cfg.Retries = nil, 0
				cfg.InputPrice, cfg.OutputPrice, cfg.Team.Main.MaxTokens = 1, 1, 8192
				cfg.Team.Reviewer.InputPrice, cfg.Team.Reviewer.OutputPrice = 1e-18, 1e-18
				setCallDailyLimit(&cfg, scope, tc.limit)
				if cfg.reservation() != .06 || cfg.route(false).after[0].estimate() <= 0 {
					t.Fatal("expected a positive review hidden in the initial reservation")
				}
				e, _ := openPrecisionEngine(t, cfg)
				job := e.db.Tasks[0]
				if !e.step(t.Context()) || len(job.Calls) != tc.calls || e.reserved != 0 || e.db.Spent != .06 ||
					(tc.calls == 1 && !strings.Contains(job.Error, "每日预算")) ||
					(tc.calls == 2 && (job.Status != "awaiting_approval" || job.Calls[1].Cost <= 0)) {
					t.Fatal("incorrect sub-unit settlement", job.Status, job.Error, len(job.Calls))
				}
			})
		}
	}
}

func TestCallDailyBudgetFallback(t *testing.T) {
	for _, scope := range []string{"global", "repo"} {
		for _, extra := range []int{0, 1} {
			name := []string{"exact", "excess"}[extra]
			t.Run(scope+"/"+name, func(t *testing.T) {
				const limit = 1_000_000
				e, f := liveHarness(t)
				applyPolicy(t, e, boundaryRolePolicy("main", 0, 0, 1))
				setCallDailyLimit(&e.cfg, scope, limit)
				e.models = &boundaryRoleModels{recorder: f, extraInput: extra}
				e.dayAt(now().AddDate(0, 0, 1))
				job := e.db.Tasks[0]
				e.bookSpend(job.Repo, limit-e.cfg.reservation())
				if !e.step(t.Context()) || len(job.Calls) == 0 || job.Calls[0].Status != "failed" || e.reserved != 0 {
					t.Fatal("expected primary failure and released holds", job.Status, job.Error)
				}
				if extra == 0 {
					if len(f.requested) != 2 || len(job.Calls) != 3 || !job.Calls[1].Fallback || job.Calls[2].Stage != "review" {
						t.Fatal("funded fallback or review skipped", job.Status, job.Error)
					}
				} else if len(f.requested) != 1 || len(job.Calls) != 1 || len(f.publications) != 0 || job.Cost != .060001 {
					t.Fatal("unfunded fallback dispatched or primary cost lost", job.Status, job.Cost, len(job.Calls))
				}
			})
		}
	}
}

func TestCallDailyBudgetNoPriorDayCredit(t *testing.T) {
	const quote = .43023999999999984
	cfg := configurePrecisionTeam(exampleRouteConfig(t, quote, false), 8, "A", "B", "C", "D")
	cfg.InputPrice, cfg.OutputPrice, cfg.Budget = 1, 12, quote
	e, _ := openPrecisionEngine(t, cfg)
	at := now().AddDate(0, 0, 1)
	e.dayAt(at)
	ctx, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("legacy task not admitted")
	}
	defer e.active[job.ID]()
	path := job.dispatch.route(false)
	for _, r := range []role{path.before[0], path.writer, path.after[0]} {
		if r.stage == "review" {
			if err := e.stage(ctx, job.ID, "reviewing", "ready for review", nil, ""); err != nil {
				t.Fatal(err)
			}
		}
		err := e.invoke(ctx, job, r, func(Models) (agent.Usage, error) {
			return agent.Usage{Input: r.profile.ContextKiB*1024 + 2656, Output: r.profile.TaskOutputLimit(r.stage)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	spent := e.db.Spent
	if canReserveDaily(spent, e.reserved, quote) || e.checkCallBudgetLocked(job, path.after[1], at) != nil {
		t.Fatal("expected the original quote to cover the regrouped sum")
	}
	// Using the live task's shrinking balance in place of the dispatch
	// quote must not let an invalid snapshot discard settled charges.
	stale := job
	stale.reservation = e.db.Tasks[0].reservation
	if stale.reservation >= quote || e.checkCallBudgetLocked(stale, path.after[1], at) == nil {
		t.Fatal("partial reservation mistaken for the full quote", stale.reservation)
	}
	e.bookSpend(job.Repo, 1e-14)
	if err := e.checkCallBudgetLocked(job, path.after[1], at); err == nil || !strings.Contains(err.Error(), "全局每日预算") {
		t.Fatal("another charge was hidden by quote regrouping", err)
	}
	// The same amount on the next day belongs to different calls.
	next := at.AddDate(0, 0, 1)
	e.dayAt(next)
	e.bookSpend(job.Repo, spent)
	if err := e.checkCallBudgetLocked(job, path.after[1], next); err == nil || !strings.Contains(err.Error(), "全局每日预算") {
		t.Fatal("yesterday's paid roles offset today's unrelated spending", err)
	}
}
