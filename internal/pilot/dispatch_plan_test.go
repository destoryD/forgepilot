package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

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
