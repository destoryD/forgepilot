package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func readDispatchPlan(t *testing.T, v TaskView) dispatchPlan {
	t.Helper()
	var out struct {
		Plan *dispatchPlan `json:"dispatch_plan"`
	}
	if err := json.Unmarshal(v.Body, &out); err != nil || out.Plan == nil {
		t.Fatal("missing dispatch plan", err)
	}
	return *out.Plan
}

func noDispatchPlan(t *testing.T, e *Engine, actor AccessEntry, task *Task) {
	t.Helper()
	v, err := e.TaskDetail(actor, task.ID, "")
	if err != nil || bytes.Contains(v.Body, []byte(`"dispatch_plan"`)) {
		t.Fatalf("unexpected plan for %s, %s: %v", actor.Role, task.Status, err)
	}
}

func TestDispatchPlanMatchesClaim(t *testing.T) {
	for _, repair := range []bool{false, true} {
		e, _ := teamHarness(t)
		applyPolicy(t, e, `{
			"agents":{
				"main":{"model":"code","prompt":"private prompt","fallback":{"model":"backup"},"rate_limit_retries":1,"retry_delay_seconds":2},
				"planner":{"enabled":true,"model":"plan"},
				"repair":{"enabled":true,"model":"fix"},
				"specialists":[
					{"name":"Index","stage":"plan","enabled":true,"when":"first","parallel":true},
					{"name":"Test plan","stage":"plan","enabled":true,"when":"first","parallel":true,"depends_on":["Index"]},
					{"name":"QA","stage":"review","enabled":true,"when":"repair"}]},
			"repo_policies":[{"repo":"demo/checkout","require_approval":true,"test_timeout_seconds":45}],
			"model_routes":[{"source":"issue","main":{"provider":"partner","model":"routed"},"reviewer":{"model":"critic"}}]
		}`)
		task := e.db.Tasks[0]
		if repair {
			task.Feedback = "correct earlier failure"
		}
		v := requireQueueDetail(t, e, task, "ready")
		p := readDispatchPlan(t, v)
		if p.Repair != repair || p.ReviewOnly || p.Route != 1 || p.Approval != "required" || p.TestTimeout != 45 ||
			bytes.Contains(v.Body, []byte("private prompt")) || bytes.Contains(v.Body, []byte("partner.invalid")) {
			t.Fatal("bad dispatch context")
		}
		w := p.Waves
		if len(w) != 4 || w[0].Stage != "plan" || w[0].Roles[0].Model != "plan" {
			t.Fatal("incorrect planning waves")
		}
		if repair {
			if p.Complexity != "complex" || len(w[0].Roles) != 1 || w[1].Roles[0].Model != "fix" ||
				w[2].Roles[0].Model != "critic" || w[3].Stage != "review" || w[3].Wave != 2 || w[3].Roles[0].Name != "QA" {
				t.Fatal("wrong repair roles")
			}
		} else {
			writer := w[2].Roles[0]
			if p.Complexity != "simple" || len(w[0].Roles) != 2 || w[0].Roles[1].Name != "Index" ||
				w[1].Wave != 2 || w[1].Roles[0].Name != "Test plan" || w[2].Stage != "code" || w[3].Roles[0].Model != "critic" ||
				writer.Model != "routed" || writer.Provider != "partner" || writer.RateLimitRetries != 1 || writer.RetryDelaySeconds != 2 ||
				writer.Fallback == nil || writer.Fallback.Model != "backup" || writer.Fallback.Provider != "default" || writer.Fallback.Reserved <= 0 {
				t.Fatal("wrong initial roles or fallback")
			}
		}
		_, job := callJob(t, e)
		holds := e.allowance.claims[job.ID]
		count := 0
		for _, wave := range w {
			for _, role := range wave.Roles {
				hold := holds[role.Name]
				if hold == nil || hold.remaining != role.Reserved {
					t.Fatal("preview differs from actual role reservation", role.Name)
				}
				count++
			}
		}
		if count != len(holds) || p.Reserved != job.reservation || p.AttemptUSD != p.Reserved {
			t.Fatal("wrong number of reservations or duplicate fallback")
		}
		noDispatchPlan(t, e, AdminEntry(), task)
	}
}

func TestDispatchPlanReviewOnlyAndReplay(t *testing.T) {
	e, _, m := failedReview(t)
	task := e.db.Tasks[0]
	noDispatchPlan(t, e, AdminEntry(), task)
	enqueueReview(t, e)
	v := requireQueueDetail(t, e, task, "ready")
	p := readDispatchPlan(t, v)
	if !p.ReviewOnly || p.Repair || p.Approval != "required" || p.Reserved != reviewQuote(t, e).EstimateUSD ||
		len(p.Waves) != 2 || p.Waves[0].Stage != "review" || p.Waves[0].Roles[0].Model != "review" ||
		p.Waves[1].Roles[0].Model != "QA" || bytes.Contains(v.Body, []byte("selection")) {
		t.Fatal("re-review preview included unapproved work or private quote")
	}
	e.cfg.PRs++
	noDispatchPlan(t, e, AdminEntry(), task)
	e.cfg.PRs--
	m.unavailable = false
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || len(m.calls) != 6 ||
		m.calls[4] != p.Waves[0].Roles[0].Model || m.calls[5] != p.Waves[1].Roles[0].Model {
		t.Fatal("review dispatched different models")
	}
	if err := e.Decide(task.ID, task.ApprovalID, "approve", ""); err != nil || task.Status != "queued" {
		t.Fatal("approval not queued", err)
	}
	noDispatchPlan(t, e, AdminEntry(), task)
}

func TestReviewQuotePlanMatchesGrant(t *testing.T) {
	for _, phase := range []string{"first", "repair"} {
		t.Run(phase, func(t *testing.T) {
			cfg := strings.Replace(reviewPolicy, `"workflow":`, `"repo_policies":[{"repo":"demo/checkout","test_timeout_seconds":46}],"workflow":`, 1)
			e, _, m := startReview(t, cfg)
			task := e.db.Tasks[0]
			if phase == "repair" {
				m.unavailable, m.bad = false, "refusal"
				if !e.step(t.Context()) || task.Status != "queued" || task.Feedback == "" {
					t.Fatal("missing repair feedback")
				}
				m.unavailable, m.bad = true, ""
				task.Next = time.Time{}
			}
			if !e.step(t.Context()) || task.Status != "failed" {
				t.Fatal("missing stopped review", task.Status)
			}
			before, calls := digest(e.db), len(m.calls)
			q := reviewQuote(t, e)
			p := q.Plan
			if p == nil || !p.ReviewOnly || p.Repair != (phase == "repair") || p.Approval != "required" ||
				p.TestTimeout != 46 || p.Reserved != q.EstimateUSD || p.AttemptUSD != q.EstimateUSD ||
				len(p.Waves) != 2 || p.Waves[0].Stage != "review" || p.Waves[1].Stage != "review" {
				t.Fatal("wrong scope in review offer", p)
			}
			role := p.Waves[0].Roles[0]
			if role.Model != "review" || role.Fallback == nil || role.Fallback.Model != "fallback" ||
				role.Fallback.Reserved <= 0 || role.Reserved <= role.Fallback.Reserved ||
				p.Waves[1].Roles[0].Model != map[string]string{"first": "QA", "repair": "second"}[phase] {
				t.Fatal("wrong reviewer or fallback", p.Waves)
			}
			if digest(e.db) != before || len(m.calls) != calls || e.reserved != 0 || e.db.ReviewCandidates[task.ID].AuthorizedRevision != "" {
				t.Fatal("preview changed the saved patch, costs or authorization")
			}
			enqueueReview(t, e)
			queued := readDispatchPlan(t, requireQueueDetail(t, e, task, "ready"))
			if !reflect.DeepEqual(*p, queued) || reviewQuote(t, e).Plan != nil {
				t.Fatal("review changed after consent or duplicated the plan")
			}
		})
	}
}

func TestReviewQuotePlanRoutingAndVisibility(t *testing.T) {
	e, _, _ := budgetReviewFixture(t, .5, 0)
	if q := reviewQuote(t, e); q.BlockedReason == "" || q.Plan != nil {
		t.Fatal("blocked quote disclosed the route")
	}
	e.cfg.Budget = 1
	first := reviewQuote(t, e)
	if first.Plan == nil || first.Plan.Route != 1 || first.Plan.Waves[0].Roles[0].Model != "routed" || first.Plan.Reserved != .69728 {
		t.Fatal("used a full attempt instead of selecting the review-only route")
	}
	task := e.db.Tasks[0]
	v, err := e.TaskDetail(AdminEntry(), task.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.ModelRoutes[0].Reviewer.Model = "updated-reviewer"
	next, err := e.TaskDetail(AdminEntry(), task.ID, v.ETag)
	if err != nil || next.ETag == v.ETag || !bytes.Contains(next.Body, []byte("updated-reviewer")) ||
		e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{first.Revision, true}) == nil {
		t.Fatal("stale same-price reviewer remained authorized")
	}
	for _, label := range []string{"token=hidden", "https://invalid.example/", "review-test-secret", privateText} {
		e.cfg.ModelRoutes[0].Reviewer.Model = label
		if q := reviewQuote(t, e); q.Plan != nil || q.Revision == "" {
			t.Fatal("sensitive model label was exposed or lost the quote")
		}
	}
}

func TestDispatchPlanStorageGate(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	task := e.db.Tasks[0]
	e.cfg.Team.Reviewer.DailyUSD = 0.000001
	draft := e.db.ReviewCandidates[task.ID]
	draft.AuthorizedRevision = e.revision()
	e.db.ReviewCandidates[task.ID] = draft
	e.fault = errors.New("storage unavailable")
	before := digest(e.db)
	v, err := e.TaskDetail(AdminEntry(), task.ID, "")
	var q queueDiagnosis
	if err != nil || json.Unmarshal(v.Body, &q) != nil || q.Gate != "storage" || q.BudgetSlot != "reviewer" || before != digest(e.db) ||
		bytes.Contains(v.Body, []byte(`"dispatch_plan"`)) || bytes.Contains(v.Body, []byte(`"review_retry"`)) {
		t.Fatal("storage fault should retain only the role budget diagnostic")
	}
}

func TestDispatchPlanReviewGateOrder(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	task := e.db.Tasks[0]
	e.cfg.ModelRoutes = []ModelRoute{{Source: task.Source, MaxAttemptUSD: 0.000001}}
	requireQueueDetail(t, e, task, "review")
	// Simulate a queued candidate with a current revision but a blocked
	// route. Reading this detail must never create a usable quote.
	draft := e.db.ReviewCandidates[task.ID]
	draft.AuthorizedRevision = e.revision()
	e.db.ReviewCandidates[task.ID] = draft
	v := requireQueueDetail(t, e, task, "route")
	if bytes.Contains(v.Body, []byte(`"dispatch_plan"`)) || bytes.Contains(v.Body, []byte(`"review_retry"`)) {
		t.Fatal("blocked review offered a dispatch plan or an actionable quote")
	}
}

func TestDispatchPlanCapAndRefresh(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	const rule = `{"model_routes":[{"source":"issue","main":{"model":"premium","input_per_million_usd":9},"max_attempt_usd":`
	applyPolicy(t, e, rule+`0.129727}]}`)
	if bytes.Contains(requireQueueDetail(t, e, task, "route").Body, []byte(`"dispatch_plan"`)) {
		t.Fatal("blocked route was offered")
	}
	applyPolicy(t, e, rule+`0.129728}]}`)
	v := requireQueueDetail(t, e, task, "ready")
	p := readDispatchPlan(t, v)
	if p.Route != 0 || p.MatchedRoute != 1 || p.MaxAttemptUSD != queueBaseUSD || p.Reserved != queueBaseUSD ||
		p.Approval != "conditional" || p.Waves[0].Roles[0].Model != "test" {
		t.Fatal("cap did not select the default models")
	}
	applyPolicy(t, e, `{"agents":{"main":{"model":"new-default"}}}`)
	next, err := e.TaskDetail(AdminEntry(), task.ID, v.ETag)
	if err != nil || next.ETag == v.ETag || readDispatchPlan(t, next).Waves[0].Roles[0].Model != "new-default" {
		t.Fatal("unchanged cost hid a model switch", err)
	}
}

func TestDispatchPlanPrivacy(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	for _, actor := range []AccessEntry{
		{Role: "admin", ID: "unknown", Scope: "all"},
		{Role: "admin", ID: "root", Scope: "selected", Repositories: []string{task.Repo}},
		{Role: "operator", Scope: "all"}, {Role: "viewer", Scope: "all"}, {Role: "approver", Scope: "all"},
	} {
		noDispatchPlan(t, e, actor, task)
	}
	for _, view := range []string{"summary", "full", "report"} {
		state, err := e.StateView(AdminEntry(), view, "")
		if err != nil || bytes.Contains(state.Body, []byte(`"dispatch_plan"`)) {
			t.Fatal("bulk response included a plan", view, err)
		}
	}
	task.Archived = true
	noDispatchPlan(t, e, AdminEntry(), task)
	task.Archived = false
	e.cfg.Disabled = []string{task.Repo}
	noDispatchPlan(t, e, AdminEntry(), task)
	e.cfg.Disabled = nil
	description := task.Description
	task.Description = "token=hidden"
	noDispatchPlan(t, e, AdminEntry(), task)
	task.Description = description
	task.Files = []string{"private/hidden.go"}
	noDispatchPlan(t, e, AdminEntry(), task)
	task.Files = nil
	e.SetProviderKeys(map[string]string{"partner": "private-key-value"})
	e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	for _, model := range []string{"copy-private-key-value", "https://private.invalid", "token=hidden", "\ufeff", " \u200b\u0300",
		"//private.invalid/path", privateText, hiddenProviderLabel, "src/private/file", "hidden\u202eoverride"} {
		e.cfg.Team = &AgentTeam{Main: agent.Profile{Fallback: &agent.Fallback{Model: model}}}
		noDispatchPlan(t, e, AdminEntry(), task)
	}
	demo := offline(t)
	if _, err := demo.ScanRepository(t.Context(), "todo", "demo/checkout"); err != nil {
		t.Fatal(err)
	}
	noDispatchPlan(t, demo, AdminEntry(), demo.db.Tasks[0])
}
