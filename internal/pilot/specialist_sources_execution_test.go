package pilot

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSpecialistSourcesExecutionRepair(t *testing.T) {
	const policy = `{"require_approval":true,"agents":{"main":{"model":"code"},"reviewer":{"model":"review"},"specialists":[
        {"name":"ManualPlan","stage":"plan","model":"plan","enabled":true,"sources":["manual"],"when":"first","input_per_million_usd":2},
        {"name":"IssuePlan","stage":"plan","model":"plan","enabled":true,"sources":["goal","issue"],"when":"first","input_per_million_usd":3},
        {"name":"IssueCheck","stage":"review","model":"QA","enabled":true,"sources":["issue"],"when":"first","input_per_million_usd":4},
        {"name":"ManualCheck","stage":"review","model":"second","enabled":true,"sources":["manual"],"when":"first","input_per_million_usd":5},
        {"name":"RepairPlan","stage":"plan","model":"plan","enabled":true,"sources":["issue","manual"],"when":"repair","input_per_million_usd":6},
        {"name":"RepairCheck","stage":"review","model":"second","enabled":true,"sources":["issue"],"when":"repair","input_per_million_usd":7}
    ]}}`
	const planIn, reviewIn = 48*1024 + 2656, 64*1024 + 2656
	const base = planIn + 8192 + reviewIn + 1536
	const repair = base + 6*planIn + 2048
	for _, tc := range []struct {
		source        string
		first, retry  float64
		names, models []string
		slots         [6]float64
		total         float64
	}{
		{"issue", (base + 3*planIn + 2048 + 4*reviewIn + 1536) / 1e6, (repair + 7*reviewIn + 1536) / 1e6,
			[]string{"IssuePlan", "主 Agent", "审查", "IssueCheck", "RepairPlan", "主 Agent", "审查", "RepairCheck"},
			[]string{"plan", "code", "review", "QA", "plan", "code", "review", "second"},
			[6]float64{0, .00026, .00034, 0, .00050, .00058}, .00208},
		{"manual", (base + 2*planIn + 2048 + 5*reviewIn + 1536) / 1e6, repair / 1e6,
			[]string{"ManualPlan", "主 Agent", "审查", "ManualCheck", "RepairPlan", "主 Agent", "审查"},
			[]string{"plan", "code", "review", "second", "plan", "code", "review"},
			[6]float64{.00018, 0, 0, .00042, .00050, 0}, .00150},
	} {
		t.Run(tc.source, func(t *testing.T) {
			e, repo, m := startReview(t, policy)
			if tc.source == "manual" {
				issue := e.db.Tasks[0]
				if err := e.Action(issue.ID, "pause"); err != nil {
					t.Fatal(err)
				}
				if err := e.Create(issue.Repo, "Manual tests", ""); err != nil {
					t.Fatal(err)
				}
			}
			job := e.db.Tasks[0]
			m.unavailable, m.bad = false, "refusal"
			for i, want := range []float64{tc.first, tc.retry} {
				quote := routeSnapshot(t, e, job.ID)
				sub, task := callJob(t, e)
				checkCallSpend(t, want, quote.AttemptUSD, e.reserved, task.reservation)
				names := tc.names[:4]
				if i > 0 {
					names = tc.names[4:]
				}
				holds := e.allowance.claims[job.ID]
				if task.ID != job.ID || len(holds) != len(names) {
					t.Fatal("wrong claim", task.ID, holds)
				}
				for _, name := range names {
					if holds[name] == nil {
						t.Fatal("missing reservation", name, holds)
					}
				}
				e.work(t.Context(), sub, task)
				if i == 0 {
					if job.Status != "queued" || !strings.Contains(job.Feedback, "logic bug") {
						t.Fatal(job.Status, job.Feedback, job.Error)
					}
					job.Next = time.Time{}
					m.bad = ""
				}
			}
			if job.Status != "awaiting_approval" || m.tests != 2 || len(repo.publications) != 0 || !slices.Equal(m.calls, tc.models) {
				t.Fatal(job.Status, job.Error, m.calls, m.tests)
			}
			db := readCallState(t, callSnapshot(t, e))
			saved := db.Tasks[0]
			var names []string
			for _, call := range saved.Calls {
				names = append(names, call.Name)
			}
			if saved.ID != job.ID || !slices.Equal(names, tc.names) {
				t.Fatal("persisted role order", names)
			}
			checkCallSpend(t, tc.total, saved.Cost, db.Spent, db.RepoSpend[job.Repo])
			checkCallSpend(t, .0002, db.RoleSpend["main"], db.RoleSpend["reviewer"])
			for i, want := range tc.slots {
				checkCallSpend(t, want, db.RoleSpend[fmt.Sprintf("specialist:%d", i+1)])
			}
			if e.reserved != 0 || len(e.allowance.claims) != 0 || len(e.allowance.seats) != 0 {
				t.Fatal("leaked reservation")
			}
		})
	}
}

func TestSpecialistSourcesExecutionReviewRestart(t *testing.T) {
	e, repo, m := startReview(t, `{"workflow":{"pause_review_failure":true},"agents":{
        "main":{"model":"code"},"reviewer":{"model":"review","fallback":{"model":"fallback"}},
        "specialists":[
            {"enabled":true,"stage":"review","name":"ManualOnly","model":"second","sources":["manual"]},
            {"enabled":true,"stage":"review","name":"IssueQA","model":"QA","sources":["issue"],"when":"first","parallel":true,"depends_on":["审查"],"input_per_million_usd":4},
            {"enabled":true,"stage":"review","name":"RepairOnly","model":"second","sources":["issue"],"when":"repair"}
        ]}}`)
	if !e.step(t.Context()) || e.db.Tasks[0].Status != "failed" || !slices.Equal(m.calls, []string{"code", "review", "fallback"}) {
		t.Fatal("review did not fail over", m.calls)
	}
	const reviewIn = 64*1024 + 2656
	const cost = (2*(reviewIn+1536) + 4*reviewIn + 1536) / 1e6
	checkCallSpend(t, cost, reviewQuote(t, e).EstimateUSD)
	enqueueReview(t, e)
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models, x.forge = e.models, repo
	m.unavailable = false
	sub, task := callJob(t, x)
	holds := x.allowance.claims[task.ID]
	if task.reviewDraft == nil || len(holds) != 2 || holds["审查"] == nil || holds["IssueQA"] == nil || holds["IssueQA"].slot != "specialist:2" {
		t.Fatal("incorrect review-only claim", holds)
	}
	checkCallSpend(t, cost, x.reserved)
	x.work(t.Context(), sub, task)
	job := x.db.Tasks[0]
	if job.Status != "awaiting_approval" || m.tests != 2 || len(repo.publications) > 0 || !slices.Equal(m.calls, []string{"code", "review", "fallback", "review", "QA"}) {
		t.Fatal(job.Status, job.Error, m.calls, m.tests)
	}
	checkCallSpend(t, .00054, x.db.Spent, job.Cost, x.db.RepoSpend[job.Repo])
	checkCallSpend(t, .00034, x.db.RoleSpend["specialist:2"])
	checkCallSpend(t, 0, x.reserved, x.db.RoleSpend["specialist:1"], x.db.RoleSpend["specialist:3"])
	callSnapshot(t, x)
}

func TestSpecialistSourcesExecutionDailyLimit(t *testing.T) {
	// After the first issue, the remaining allowance cannot cover another review.
	e, _, m := startReview(t, `{"require_approval":true,"agents":{"main":{"model":"code"},"reviewer":{"model":"review"},"specialists":[
        {"enabled":true,"stage":"review","name":"IssueQA","model":"QA","sources":["issue"],"daily_usd":0.06973}
    ]}}`)
	m.unavailable = false
	if !e.step(t.Context()) || e.db.Tasks[0].Status != "awaiting_approval" {
		t.Fatal(m.calls)
	}
	repo := e.db.Tasks[0].Repo
	if err := e.enqueue(candidate{repo: repo, source: "issue", key: "102", title: "Another issue"}); err != nil {
		t.Fatal(err)
	}
	issue := e.db.Tasks[0]
	if err := e.Create(repo, "Manual tests", ""); err != nil {
		t.Fatal(err)
	}
	manual := e.db.Tasks[0]
	if status := e.AllowanceStatus(); status.Blocked != 1 || allowanceRow(t, status, "specialist:1").Blocked != 1 {
		t.Fatal("only the issue should wait for the daily limit", status)
	}
	if !e.step(t.Context()) || manual.Status != "awaiting_approval" || issue.Status != "queued" || issue.Attempt != 0 || !slices.Equal(m.calls, []string{"code", "review", "QA", "code", "review"}) {
		t.Fatal("manual task blocked by an unrelated role", manual.Status, issue.Status, m.calls)
	}
	checkCallSpend(t, .0001, e.db.RoleSpend["specialist:1"])
	callSnapshot(t, e)
}
