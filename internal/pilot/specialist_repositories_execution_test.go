package pilot

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// The issue route costs $0.19792 for a writer and reviewer. Either
// specialist pushes it past the cap, but the original team still fits.
func repositoryReviewHarness(t *testing.T, approval bool) (*Engine, *reviewRepo, *reviewModels) {
	t.Helper()
	fixture, repo, m := startReview(t, `{"require_approval":true}`)
	cfg := fixture.defaults
	cfg.Data = t.TempDir()
	for _, name := range []string{"demo/catalog", "demo/inventory"} {
		r := cfg.Repos[0]
		r.Name = name
		cfg.Repos = append(cfg.Repos, r)
	}
	e, err := Open(cfg, repo, fixture.models, fixture.test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	applyPolicy(t, e, fmt.Sprintf(`{
        "require_approval":%t,"workflow":{"pause_review_failure":true},
        "agents":{"main":{"model":"code"},"reviewer":{"model":"review"},"specialists":[
            {"name":"Audit","stage":"review","enabled":true,"model":"QA","when":"first",
             "repositories":["demo/checkout","demo/catalog"],"sources":["issue","goal"],"daily_usd":0.06973},
            {"name":"RepairPlan","stage":"plan","enabled":true,"model":"plan","when":"repair",
             "repositories":["demo/checkout"],"sources":["issue"]}
        ]},
        "model_routes":[{"source":"issue","max_attempt_usd":0.205,
            "reviewer":{"model":"routed","input_per_million_usd":2}}]
    }`, approval))
	if n, err := e.ScanRepository(t.Context(), "issue", "demo/checkout"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	return e, repo, m
}

func TestSpecialistRepositoriesDispatch(t *testing.T) {
	e, repo, m := repositoryReviewHarness(t, true)
	first := e.db.Tasks[0]
	req := workflowInput(t, e, "", "{}")
	preview := checkWorkflowSlots(t, e, req, [4]string{})
	if len(preview.First.Waves) != 3 || preview.First.Waves[2].Roles[0].Name != "Audit" ||
		len(preview.Repair.Waves) != 3 || preview.Repair.Waves[0].Roles[0].Name != "RepairPlan" {
		t.Fatal("wrong checkout workflow", preview.First, preview.Repair)
	}
	for _, name := range []string{first.Repo, "demo/inventory"} {
		goal := goalPlan()
		goal.Repo = name
		q := goalQuote(t, e, AdminEntry(), goal)
		want := .129728
		if name == first.Repo {
			want = .199456
		}
		checkCallSpend(t, want*float64(len(goal.Steps)), q.AttemptUSD)
		for _, step := range q.Steps {
			checkCallSpend(t, want, step.AttemptUSD)
		}
	}
	m.unavailable, m.bad = false, "refusal"
	for _, phase := range []struct {
		role, slot    string
		cost, preview float64
	}{
		{"Audit", "specialist:1", .199456, preview.First.Reserved},
		{"RepairPlan", "specialist:2", .183584, preview.Repair.Reserved},
	} {
		quote := routeSnapshot(t, e, first.ID)
		sub, job := callJob(t, e)
		holds := e.allowance.claims[job.ID]
		if job.ID != first.ID || quote.Route != 0 || quote.MatchedRoute != 1 || quote.Blocked ||
			len(holds) != 3 || holds[phase.role] == nil || holds[phase.role].slot != phase.slot {
			t.Fatal("wrong fallback or hold", quote, holds)
		}
		checkCallSpend(t, phase.cost, phase.preview, quote.AttemptUSD, e.reserved, job.reservation)
		e.work(t.Context(), sub, job)
		if phase.role == "Audit" {
			if first.Status != "queued" || first.Feedback == "" {
				t.Fatal("audit refusal did not schedule a repair", first.Status, first.Error)
			}
			first.Next = time.Time{}
			m.bad = ""
		}
	}
	if first.Status != "awaiting_approval" || !slices.Equal(m.calls, []string{"code", "review", "QA", "plan", "code", "review"}) {
		t.Fatal(first.Status, first.Error, m.calls)
	}
	// The first audit consumed enough of the shared role allowance to
	// block catalog, but inventory must still use the winning route.
	scan := func(name string) *Task {
		t.Helper()
		if n, err := e.ScanRepository(t.Context(), "issue", name); err != nil || n != 1 {
			t.Fatal(name, n, err)
		}
		return e.db.Tasks[0]
	}
	catalog, inventory := scan("demo/catalog"), scan("demo/inventory")
	req.Repo = catalog.Repo
	checkWorkflowSlots(t, e, req, [4]string{"specialist:1", "", "specialist:1", ""})
	req.Repo = inventory.Repo
	other := checkWorkflowSlots(t, e, req, [4]string{})
	if len(other.First.Waves) != 2 || len(other.Repair.Waves) != 2 || other.First.Route != 1 {
		t.Fatal("unrelated roles in inventory preview", other.First, other.Repair)
	}
	if status := e.AllowanceStatus(); status.Blocked != 1 || allowanceRow(t, status, "specialist:1").Blocked != 1 {
		t.Fatal("only catalog should wait for the shared allowance", status)
	}
	quote := routeSnapshot(t, e, inventory.ID)
	sub, job := callJob(t, e)
	if job.ID != inventory.ID || quote.Route != 1 || quote.MatchedRoute != 0 || len(e.allowance.claims[job.ID]) != 2 {
		t.Fatal("wrong inventory claim", job.ID, quote)
	}
	checkCallSpend(t, .19792, quote.AttemptUSD, other.First.Reserved, other.Repair.Reserved, e.reserved)
	e.work(t.Context(), sub, job)
	if catalog.Attempt != 0 || catalog.Status != "queued" || inventory.Status != "awaiting_approval" ||
		!slices.Equal(m.calls[6:], []string{"code", "routed"}) || m.tests != 3 || len(repo.publications) != 0 {
		t.Fatal(catalog.Status, inventory.Status, inventory.Error, m.calls)
	}
	db := readCallState(t, callSnapshot(t, e))
	checkCallSpend(t, .0006, first.Cost, db.RepoSpend[first.Repo])
	checkCallSpend(t, .00028, inventory.Cost, db.RepoSpend[inventory.Repo])
	checkCallSpend(t, .00088, db.Spent)
	checkCallSpend(t, .0001, db.RoleSpend["specialist:1"], db.RoleSpend["specialist:2"])
	checkCallSpend(t, 0, db.RepoSpend[catalog.Repo], e.reserved)
}

func TestSpecialistRepositoriesReviewRestart(t *testing.T) {
	for _, tc := range []struct {
		repo          string
		review, total float64
		calls         []string
	}{
		{"demo/checkout", .139456, .0003, []string{"code", "review", "review", "QA"}},
		{"demo/inventory", .13792, .00028, []string{"code", "routed", "routed"}},
	} {
		t.Run(tc.repo, func(t *testing.T) {
			e, repo, m := repositoryReviewHarness(t, false)
			if first := e.db.Tasks[0]; first.Repo != tc.repo {
				if err := e.Action(first.ID, "pause"); err != nil {
					t.Fatal(err)
				}
				if n, err := e.ScanRepository(t.Context(), "issue", tc.repo); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || job.Status != "failed" || !slices.Equal(m.calls, tc.calls[:2]) {
				t.Fatal("review outage", job.Status, job.Error, m.calls)
			}
			req := workflowInput(t, e, "", "{}")
			req.Repo = job.Repo
			preview := checkWorkflowSlots(t, e, req, [4]string{})
			checkCallSpend(t, tc.review, preview.ReviewFirst.Reserved, reviewQuote(t, e).EstimateUSD)
			enqueueReview(t, e)
			x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			x.models, x.forge = e.models, repo
			m.unavailable = false
			sub, review := callJob(t, x)
			holds := x.allowance.claims[job.ID]
			if review.ID != job.ID || review.reviewDraft == nil || len(holds) != len(tc.calls)-2 ||
				holds["审查"] == nil || (holds["Audit"] != nil) != (tc.repo == "demo/checkout") {
				t.Fatal("review-only restart changed role set", review.ID, holds)
			}
			checkCallSpend(t, tc.review, x.reserved)
			x.work(t.Context(), sub, review)
			saved := x.find(job.ID)
			if saved.Status != "awaiting_approval" || m.tests != 2 || len(repo.publications) != 0 || !slices.Equal(m.calls, tc.calls) {
				t.Fatal(saved.Status, saved.Error, m.calls)
			}
			checkCallSpend(t, tc.total, saved.Cost, x.db.Spent, x.db.RepoSpend[tc.repo])
			checkCallSpend(t, 0, x.reserved, x.db.RoleSpend["specialist:2"])
			callSnapshot(t, x)
		})
	}
}

func TestSpecialistRepositoriesContextPreflight(t *testing.T) {
	e, repo, m := repositoryReviewHarness(t, true)
	m.unavailable = false
	applyPolicy(t, e, `{"agents":{"main":{"model":"code"},"reviewer":{"model":"review"},
		"specialists":[{"name":"Small","enabled":true,"stage":"review","model":"QA","context_kib":8,
		"repositories":["demo/checkout"],"sources":["manual"]}]}}`)
	job := newContextTask(t, e)
	plan := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready"))
	if plan.ContextLimitStage != "review" || !e.step(t.Context()) || job.Status != "failed" ||
		len(m.calls) != 0 || e.db.Spent != 0 || e.reserved != 0 {
		t.Fatal("missing preflight before the first paid call", plan.ContextLimitStage, job.Status, job.Error, m.calls)
	}
	if err := e.Create("demo/inventory", job.Title, job.Description); err != nil {
		t.Fatal(err)
	}
	other := e.db.Tasks[0]
	plan = readDispatchPlan(t, requireQueueDetail(t, e, other, "ready"))
	if plan.ContextLimitStage != "" || !e.step(t.Context()) || other.Status != "awaiting_approval" ||
		!slices.Equal(m.calls, []string{"code", "review"}) || len(repo.publications) != 0 {
		t.Fatal("unrelated context limit", plan.ContextLimitStage, other.Status, other.Error, m.calls)
	}
	checkCallSpend(t, .0002, e.db.Spent, other.Cost)
}
