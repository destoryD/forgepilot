package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func allowanceRow(t *testing.T, status AllowanceStatus, slot string) RoleAllowance {
	t.Helper()
	for _, row := range status.Roles {
		if row.Slot == slot {
			return row
		}
	}
	t.Fatalf("missing allowance slot %s", slot)
	return RoleAllowance{}
}

func TestAllowanceStatusClaimAndRestart(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"model_concurrency":2,"agents":{"main":{"max_concurrency":1,"daily_usd":0.06,"attempt_usd":0.06}}}`)
	if err := e.Create("demo/checkout", "next", ""); err != nil {
		t.Fatal(err)
	}
	if got := e.AllowanceStatus(); got.Blocked != 0 || got.Reserved != 0 || len(e.allowance.claims) != 0 || got.QueueStatus != "checked" {
		t.Fatal("a read claimed work or rejected an exactly funded task", got)
	}
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("claim")
	}
	release, err := e.acquireModel(sub, job, job.dispatch.route(false).writer)
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Team.Main.Concurrency = 4
	active := e.AllowanceStatus()
	main := allowanceRow(t, active, "main")
	if active.Blocked != 1 || main.Blocked != 1 || main.Reserved != .06 || main.Available != 0 || main.Spent != 0 ||
		active.ActiveCalls != 1 || active.ModelConcurrency != 2 || main.MaxConcurrency != 4 || main.EffectiveConcurrency != 1 ||
		main.ActiveCalls != 1 || active.Running != 1 || active.Reserved != job.reservation || active.Available != e.cfg.Budget-job.reservation {
		t.Fatal("wrong admission, reservation or in-flight limits", active)
	}
	release()
	if got := allowanceRow(t, e.AllowanceStatus(), "main"); got.EffectiveConcurrency != 4 || got.ActiveCalls != 0 || got.Reserved != .06 {
		t.Fatal("seat and task lifetimes were conflated", got)
	}
	e.cfg.Team.Main.Concurrency = 1
	if _, _, ok := e.claim(t.Context()); ok {
		t.Fatal("engine disagrees with the reported daily block")
	}
	e.work(t.Context(), sub, job)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	settled := x.AllowanceStatus()
	main = allowanceRow(t, settled, "main")
	if main.Spent != .0001 || main.Reserved != 0 || main.Blocked != 1 || math.Abs(main.Available-.0599) > 1e-12 ||
		settled.Spent != x.db.Spent || settled.ActiveCalls != 0 || settled.Reserved != 0 || settled.Blocked != 1 {
		t.Fatal("settled cost or queued block lost on restart", settled)
	}
	// The read projects tomorrow without changing the real dispatch day.
	x.db.Day, x.db.PRs = "1999-01-01", x.cfg.PRs
	x.db.Tasks[0].ReservedPR = true
	x.db.RepoSpend = map[string]float64{"demo/checkout": x.cfg.Budget}
	x.repoLoad = map[string]repoLoad{"unchanged": {Running: 9}}
	tag := x.revisionPulse.tag
	before, _ := json.Marshal(x.db)
	disk, err := os.ReadFile(x.path)
	if err != nil {
		t.Fatal(err)
	}
	fresh := x.AllowanceStatus()
	after, _ := json.Marshal(x.db)
	current, err := os.ReadFile(x.path)
	if err != nil || !bytes.Equal(before, after) || !bytes.Equal(disk, current) || tag != x.revisionPulse.tag ||
		x.repoLoad["unchanged"].Running != 9 || len(x.allowance.claims) != 0 {
		t.Fatal("read mutated engine state, cache, revision or volume")
	}
	if fresh.Day != now().Format(time.DateOnly) || fresh.Spent != 0 || fresh.Available != x.cfg.Budget ||
		fresh.Blocked != 0 || allowanceRow(t, fresh, "main").Available != .06 {
		t.Fatal("wrong UTC projection", fresh)
	}
	if !x.step(t.Context()) || len(f.requested) != 2 {
		t.Fatal("engine disagrees with projected UTC day")
	}
}

func TestAllowanceTaskDetail(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .06}}
	task := e.db.Tasks[0]
	admin := AccessEntry{Role: "admin", Scope: "all"}
	detail := func(actor AccessEntry, prior string) TaskView {
		t.Helper()
		view, err := e.TaskDetail(actor, task.ID, prior)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	field := []byte(`"role_budget_slot"`)
	first := detail(admin, "")
	if len(first.Body) == 0 || bytes.Contains(first.Body, field) {
		t.Fatal("exactly funded job showed a role block")
	}
	e.db.Spent = .05 // An old ledger without per-role attribution.
	blocked := detail(admin, first.ETag)
	if !bytes.Contains(blocked.Body, []byte(`"role_budget_slot":"main"`)) || blocked.ETag == first.ETag ||
		len(detail(admin, blocked.ETag).Body) != 0 {
		t.Fatal("incorrect role projection or conditional response")
	}
	for _, actor := range []AccessEntry{{Role: "viewer", Scope: "all"}, {Role: "operator", Scope: "all"}, {Role: "admin", Scope: "selected", Repositories: []string{task.Repo}}} {
		view := detail(actor, blocked.ETag)
		if len(view.Body) == 0 || bytes.Contains(view.Body, field) {
			t.Fatal("unauthorized role projection", actor.Role)
		}
	}
	e.db.Paused = true
	if !bytes.Contains(detail(admin, "").Body, field) || e.AllowanceStatus().Blocked != 0 {
		t.Fatal("task estimate and global gate were conflated")
	}
	e.db.RoleSpend = map[string]float64{"reviewer": .05}
	if bytes.Contains(detail(admin, blocked.ETag).Body, field) {
		t.Fatal("still blocked after resolving attribution")
	}
	e.db.RoleSpend = nil
	e.db.Pending = map[string]forge.Publication{task.ID: {}}
	if bytes.Contains(detail(admin, "").Body, field) || task.Attempt != 0 || len(e.allowance.claims) != 0 {
		t.Fatal("charged a replay or mutated the queue")
	}
}

func TestAllowanceStatusHistoricalSlots(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Team = &AgentTeam{Specialists: []Specialist{{
		Name: "private-renamed", Stage: "review", OptionalAgent: OptionalAgent{Profile: agent.Profile{DailyUSD: .5}},
	}}}
	e.db.Paused, e.db.Spent, e.reserved = true, .5, .25
	e.db.RoleSpend = map[string]float64{"main": .125, "planner": .0625, "specialist:1": .125, "specialist:3": .125}
	e.allowance.claims = map[string]map[string]*roleHold{"private-job": {"private-old": {slot: "specialist:4", remaining: .25}}}
	e.allowance.seats = map[*modelSeat]bool{{slot: "specialist:4", roleLimit: 3, model: "private-model"}: true}
	v := e.AllowanceStatus()
	renamed := allowanceRow(t, v, "specialist:1")
	retired := allowanceRow(t, v, "specialist:3")
	running := allowanceRow(t, v, "specialist:4")
	if len(v.Roles) != 7 || !renamed.Configured || renamed.Enabled || renamed.Spent != .125 || renamed.Available != .3125 ||
		v.Unattributed != .0625 || retired.Configured || retired.Enabled || retired.Spent != .125 || retired.Available != 0 ||
		running.Configured || running.Enabled || running.Reserved != .25 || running.EffectiveConcurrency != 3 || running.ActiveCalls != 1 {
		t.Fatal("wrong legacy attribution, retired or renamed slot", v)
	}
	e.db.Day = "2000-01-01"
	v = e.AllowanceStatus()
	if len(v.Roles) != 6 || v.Spent != 0 || v.Unattributed != 0 || v.Reserved != .25 || v.ActiveCalls != 1 ||
		allowanceRow(t, v, "specialist:4").Reserved != .25 || allowanceRow(t, v, "specialist:1").Available != .5 {
		t.Fatal("UTC rollover retained old costs or lost open work", v)
	}
}

func TestAllowanceStatusDispatchGates(t *testing.T) {
	e, f := liveHarness(t)
	gh := &limitedForge{recorder: f}
	e.forge = gh
	e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .06}, Reviewer: agent.Profile{DailyUSD: .1}}
	e.db.Spent = .05 // unknown old cost applies to both roles
	task := e.db.Tasks[0]
	check := func(status string, blocked int) {
		t.Helper()
		v := e.AllowanceStatus()
		if v.QueueStatus != status || v.Blocked != blocked || allowanceRow(t, v, "main").Blocked != blocked ||
			allowanceRow(t, v, "reviewer").Blocked != 0 || gh.reads != 0 {
			t.Fatal("incorrect first dispatch gate", status, blocked, v)
		}
	}
	check("checked", 1)
	e.fault, e.runnerDown, e.db.Paused, e.cfg.Workers, gh.active = errors.New("private"), true, true, 1, forge.ErrRateLimited
	e.active[task.ID] = func() {}
	check("storage", 0)
	e.fault = nil
	check("runner", 0)
	e.runnerDown = false
	check("paused", 0)
	e.db.Paused = false
	check("workers", 0)
	delete(e.active, task.ID)
	check("github", 0)
	gh.active = nil
	for _, skip := range []func(*Task){
		func(v *Task) { v.Paused = true },
		func(v *Task) { v.Status = "failed" },
		func(v *Task) { v.Next = now().Add(time.Hour) },
		func(v *Task) { v.DependsOn = []string{"missing"} },
		func(v *Task) { v.Number = 42 },
		func(v *Task) { v.ReviewSource = 1 },
	} {
		copy := *task
		skip(&copy)
		e.db.Tasks[0] = &copy
		check("checked", 0)
	}
	e.db.Tasks[0] = task
	e.cfg.Disabled = []string{task.Repo}
	check("checked", 0)
	e.cfg.Disabled = nil
	e.db.PRs = e.cfg.PRs
	check("checked", 0)
	task.ReservedPR = true
	check("checked", 1)
	e.db.Pending = map[string]forge.Publication{task.ID: {}}
	check("checked", 0)
	e.db.Pending = nil
	e.cfg.Repos[0].DailyUSD = .1
	check("checked", 0)
	e.cfg.Repos[0].DailyUSD = 0
	e.cfg.Budget = .15
	check("checked", 0)
	e.cfg.Budget = 10
	e.cfg.ModelRoutes = []ModelRoute{{Source: task.Source, MaxAttemptUSD: .01}}
	check("checked", 0)
	e.cfg.ModelRoutes = nil
	e.cfg.Team.Main.DailyUSD = 0
	e.cfg.Team.Main.AttemptUSD = .01
	check("checked", 0)
	e.cfg.Team.Main.AttemptUSD = 0
	if got := e.AllowanceStatus(); got.Blocked != 1 || allowanceRow(t, got, "reviewer").Blocked != 1 {
		t.Fatal("unlimited role masked a later daily limit", got)
	}
}

type allowanceCooldown struct {
	*limitedForge
	checks int
}

func (f *allowanceCooldown) RateLimit() error {
	f.checks++
	return f.active
}

func TestAllowanceStatusGitHubDeadline(t *testing.T) {
	e, recorder := liveHarness(t)
	gh := &allowanceCooldown{limitedForge: &limitedForge{recorder: recorder}}
	e.forge = gh
	until := now().Add(3 * time.Minute).Truncate(time.Second).Add(123456789 * time.Nanosecond)
	local := until.In(time.FixedZone("private-zone", 8*3600))
	deadline := until.Format(time.RFC3339Nano)
	tag := e.revisionPulse.tag
	check := func(status, want string) {
		t.Helper()
		before := gh.checks
		v := e.AllowanceStatus()
		raw, err := json.Marshal(v)
		if err != nil || v.QueueStatus != status || v.GitHubRetryAt != want ||
			bytes.Contains(raw, []byte(`"github_retry_at"`)) != (want != "") || bytes.Contains(raw, []byte("private-")) {
			t.Fatalf("unexpected allowance snapshot: %s, %v", raw, err)
		}
		if gh.reads != 0 || gh.checks-before != 1 || tag != e.revisionPulse.tag {
			t.Fatal("read must use one local observation without changing state")
		}
	}
	check("checked", "")
	for _, err := range []error{
		forge.ErrRateLimited, errors.New("private-adapter"), (*forge.RateLimitError)(nil),
		&forge.RateLimitError{}, &forge.RateLimitError{RetryAt: now().Add(-time.Second)},
		&forge.RateLimitError{RetryAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		gh.active = err
		check("github", "")
	}
	gh.active = errors.Join(errors.New("private-adapter"), &forge.RateLimitError{RetryAt: local})
	check("github", deadline)
	e.cfg.Workers = 1
	e.active[e.db.Tasks[0].ID] = func() {}
	check("workers", deadline)
	e.db.Paused = true
	check("paused", deadline)
	e.runnerDown = true
	check("runner", deadline)
	e.fault = errors.New("private-storage")
	check("storage", deadline)
	e.cfg.Mode = "demo"
	before := gh.checks
	if v := e.AllowanceStatus(); v.QueueStatus != "demo" || v.GitHubRetryAt != "" || gh.checks != before {
		t.Fatal("demo should not inspect GitHub state", v)
	}
}

func TestAllowanceStatusRoutesAndFallback(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .19, Fallback: &agent.Fallback{Model: "private-backup", InputPrice: 2, OutputPrice: 2}}}
	e.cfg.ModelRoutes = []ModelRoute{{Source: task.Source, Main: &ModelTarget{Model: "private-expensive", InputPrice: 1.1, OutputPrice: 1.1}}}
	e.db.Spent = .008
	v := e.AllowanceStatus()
	if v.Blocked != 1 || allowanceRow(t, v, "main").Blocked != 1 {
		t.Fatal("route and fallback costs were not jointly evaluated", v)
	}
	if _, _, ok := e.claim(t.Context()); ok {
		t.Fatal("engine admitted an unaffordable route")
	}
	e.cfg.ModelRoutes[0].MaxAttemptUSD = e.cfg.routeEstimates().prices[0].first
	v = e.AllowanceStatus()
	if v.Blocked != 0 {
		t.Fatal("route price fallback was ignored", v)
	}
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("default route refused")
	}
	defer e.active[job.ID]()
	calls := 0
	err := e.invoke(sub, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		calls++
		active := e.AllowanceStatus()
		main := allowanceRow(t, active, "main")
		want := .18
		if calls == 2 {
			want = .12
		}
		if active.ActiveCalls != 1 || main.ActiveCalls != 1 || math.Abs(main.Reserved-want) > 1e-12 {
			t.Fatal("incorrect reservation or duplicate model seats", active)
		}
		if calls == 1 {
			return agent.Usage{Input: 100}, context.DeadlineExceeded
		}
		return agent.Usage{Input: 10}, nil
	})
	main := allowanceRow(t, e.AllowanceStatus(), "main")
	if err != nil || calls != 2 || main.ActiveCalls != 0 || main.Reserved != 0 || math.Abs(main.Spent-.00012) > 1e-12 {
		t.Fatal("fallback was charged incorrectly", err, main)
	}
}

func TestAllowanceStatusReviewOnly(t *testing.T) {
	e, _, m := failedReview(t)
	e.cfg.Team.Main.DailyUSD = .06
	e.cfg.Team.Reviewer.DailyUSD = .2
	enqueueReview(t, e)
	before := len(m.calls)
	if v := e.AllowanceStatus(); v.Blocked != 0 {
		t.Fatal("excluded coding steps blocked a review-only retry", v)
	}
	e.db.Spent += .1
	e.db.RoleSpend["reviewer"] += .1
	if v := e.AllowanceStatus(); v.Blocked != 1 || allowanceRow(t, v, "reviewer").Blocked != 1 {
		t.Fatal("review-only cost ignored", v)
	}
	e.cfg.Team.Reviewer.Model = "private-replacement"
	if v := e.AllowanceStatus(); v.Blocked != 0 || len(e.db.ReviewCandidates) != 1 || e.db.Tasks[0].ReviewSource == 0 || len(m.calls) != before {
		t.Fatal("status mutated or counted a stale review authorization", v)
	}
}

func TestAllowanceStatusPlannerAndRollover(t *testing.T) {
	dir := t.TempDir()
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, dir, f)
	req := planningRequest(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	offer, _, err := e.startPlan(ctx, cancel, req)
	if err != nil {
		t.Fatal(err)
	}
	v := e.AllowanceStatus()
	r := allowanceRow(t, v, "planner")
	if v.Reserved != offer.Estimate || v.Running != 1 || v.ActiveCalls != 1 || r.ActiveCalls != 1 || r.Reserved != offer.Estimate ||
		r.Available != 3-offer.Estimate || r.Attempt != 0 || r.MaxConcurrency != 1 {
		t.Fatal("planner does not share the ledger", v)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := openPlanning(t, dir, f)
	v = x.AllowanceStatus()
	r = allowanceRow(t, v, "planner")
	if v.Spent != offer.Estimate || r.Spent != v.Spent || v.Reserved != 0 || v.ActiveCalls != 0 || v.Running != 0 || f.requests.Load() != 0 {
		t.Fatal("interrupted planner was lost or retried", v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), req.Key) || strings.Contains(string(raw), req.Repo) {
		t.Fatal("planner identity was exposed")
	}
}

func TestAllowanceStatusConcurrentReadsAndRepair(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"specialists":[{"stage":"review","name":"only repair","enabled":true,"when":"repair","daily_usd":0.1}]}}`)
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("first attempt should skip repair specialist")
	}
	defer e.active[job.ID]()
	for _, title := range []string{"second", "third"} {
		if err := e.Create(job.Repo, title, ""); err != nil {
			t.Fatal(err)
		}
		e.db.Tasks[0].Feedback = "repair"
	}
	e.db.Spent = .06
	e.db.RoleSpend = map[string]float64{"specialist:1": .06}
	e.find(job.ID).Files = []string{"src/f"}
	e.db.Tasks[0].Files = []string{"src/f/g.go"}
	if got := e.AllowanceStatus(); got.Blocked != 1 || allowanceRow(t, got, "specialist:1").Blocked != 1 {
		t.Fatal("path conflict should suppress the second repair", got)
	}
	e.cfg.Repos[0].Workers = 1
	if got := e.AllowanceStatus(); got.Blocked != 0 {
		t.Fatal("repository worker limit was ignored", got)
	}
	e.cfg.Repos[0].Workers = 0
	e.db.Tasks[0].Files = nil
	var readers sync.WaitGroup
	for range 3 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for range 50 {
				v := e.AllowanceStatus()
				if v.Blocked != 2 || v.ActiveCalls != v.Roles[0].ActiveCalls || v.ActiveCalls > 1 || v.Reserved != job.reservation {
					t.Error("torn read", v)
					return
				}
			}
		}()
	}
	for range 50 {
		release, err := e.acquireModel(sub, job, job.dispatch.route(false).writer)
		if err != nil {
			t.Error(err)
			break
		}
		release()
	}
	readers.Wait()
	if len(e.allowance.claims) != 1 || len(e.allowance.seats) != 0 || len(e.allowance.claims[job.ID]) != 2 {
		t.Fatal("status changed live seats or claims")
	}
}
