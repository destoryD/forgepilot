package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRepoLimitValidation(t *testing.T) {
	e, _ := liveHarness(t)
	cfg := e.cfg
	for _, tc := range []struct {
		workers int
		budget  float64
		valid   bool
	}{
		{0, 0, true}, {64, 1e9, true}, {1, cfg.reservation(), true},
		{-1, 0, false}, {65, 0, false}, {1, -1, false}, {0, math.NaN(), false}, {1, math.Inf(1), false},
		{1, 1e9 + 1, false}, {1, cfg.reservation() / 2, false},
	} {
		cfg.Repos[0].Workers = tc.workers
		cfg.Repos[0].DailyUSD = tc.budget
		if err := cfg.Validate(); (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestRepoLimitsOmittedPreserveSettings(t *testing.T) {
	e := offline(t)
	cfg := e.defaults
	legacy := `{"name":"demo/checkout","base":"main","paths":["checkout/"],"test_image":"","test_command":null}`
	raw, err := json.Marshal(cfg.Repos[0])
	if err != nil || string(raw) != legacy {
		t.Fatalf("legacy deployment fingerprint changed: %s %v", raw, err)
	}
	applyPolicy(t, e, `{"workers":5,"daily_usd":14}`)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	load := x.currentRepoLoad()["demo/checkout"]
	if x.db.Paused || load.Workers != 5 || load.Budget != 14 {
		t.Fatal("lost global settings", load)
	}
	x.cfg.Repos[0].Workers, x.cfg.Repos[0].DailyUSD = 15, 30
	if x.currentRepoLoad()["demo/checkout"] != load {
		t.Fatal("repository exceeded global limits")
	}
}

func readRepoLimits(t *testing.T, e *Engine) map[string]repoLoad {
	t.Helper()
	raw, err := e.View()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"repo_spend"`)) {
		t.Fatal("internal ledger exposed")
	}
	var state struct {
		Limits map[string]repoLoad `json:"repo_limits"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state.Limits
}

func TestRepoLimitsConcurrentClaims(t *testing.T) {
	e, _ := liveHarness(t)
	ctx := t.Context()
	e.cfg.Workers = 8
	first := e.cfg.Repos[0].Name
	e.cfg.Repos[0].Workers = 1
	second := e.cfg.Repos[0]
	second.Name = "Demo/Catalog"
	second.Workers = 4
	estimate := e.cfg.reservation()
	second.DailyUSD = 2 * estimate
	e.cfg.Repos = append(e.cfg.Repos, second)
	if err := e.cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		for _, repo := range []string{first, second.Name} {
			if err := e.Create(repo, fmt.Sprintf("task %d", i), ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	type claim struct {
		ctx context.Context
		t   Task
	}
	claimed := make(chan claim, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if sub, task, ok := e.claim(ctx); ok {
				claimed <- claim{sub, task}
			}
		}()
	}
	wg.Wait()
	close(claimed)
	load := readRepoLimits(t, e)
	a, b := load[first], load[second.Name]
	if len(claimed) != 3 || a.Running != 1 || a.Workers != 1 || a.Reserved != estimate || b.Running != 2 || b.Workers != 4 || b.Reserved != 2*estimate || b.Budget != 2*estimate {
		t.Fatal("concurrent claims exceeded limits or blocked another repository", load)
	}
	for job := range claimed {
		e.work(ctx, job.ctx, job.t)
	}
	load = readRepoLimits(t, e)
	a, b = load[first], load[second.Name]
	if a.Running+b.Running != 0 || a.Reserved+b.Reserved != 0 || a.Spent == 0 || b.Spent != 2*a.Spent || e.db.RepoSpend["demo/catalog"] != b.Spent {
		t.Fatal("per-repository settlement failed", load)
	}
}

func TestRepoLimitsSettleWhileActive(t *testing.T) {
	e, _ := liveHarness(t)
	ctx := t.Context()
	sub, task, ok := e.claim(ctx)
	if !ok {
		t.Fatal("missing task")
	}
	estimate := e.cfg.reservation()
	charged := estimate / 8
	if err := e.recordCall(task.ID, CallRecord{Status: "failed", Cost: charged}, estimate/2); err != nil {
		t.Fatal(err)
	}
	load := readRepoLimits(t, e)[task.Repo]
	if load.Running != 1 || load.Spent != charged || load.Reserved != estimate/2 {
		t.Fatal("active settlement not visible", load)
	}
	if err := e.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	e.work(ctx, sub, task)
	load = readRepoLimits(t, e)[task.Repo]
	if load.Running != 0 || load.Spent != charged || load.Reserved != 0 {
		t.Fatal("cancel lost charge or retained reservation", load)
	}
}

func TestRepoBudgetApprovalReplay(t *testing.T) {
	e, f := liveHarness(t)
	ctx := t.Context()
	repo := e.cfg.Repos[0].Name
	e.cfg.Repos[0].DailyUSD = e.cfg.reservation()
	e.cfg.Approval = true
	root := e.db.Tasks[0]
	if !e.step(ctx) || root.Status != "awaiting_approval" {
		t.Fatal(root)
	}
	charge := root.Cost
	if charge <= 0 || e.db.RepoSpend[repo] != charge {
		t.Fatal("missing charge")
	}
	if err := e.Create(repo, "other", ""); err != nil {
		t.Fatal(err)
	}
	if e.step(ctx) {
		t.Fatal("unfunded model attempt started")
	}
	if err := e.Decide(root.ID, root.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	if !e.step(ctx) || root.Status != "pr_open" || len(f.requested) != 1 || e.db.RepoSpend[repo] != charge {
		t.Fatal("approval replay blocked or charged again")
	}
	if e.step(ctx) {
		t.Fatal("budget lost after replay")
	}
	e.db.Day = "2000-01-01"
	if spent := readRepoLimits(t, e)[repo].Spent; spent != 0 || e.db.Spent != 0 {
		t.Fatal("daily counters survived a new UTC day")
	}
	if !e.step(ctx) || len(f.requested) != 2 {
		t.Fatal("new day did not unlock model execution")
	}
}

func TestRepoSpendRestarts(t *testing.T) {
	e, f := liveHarness(t)
	if !e.step(t.Context()) || e.db.Spent == 0 {
		t.Fatal("missing test spend")
	}
	repo := e.cfg.Repos[0].Name
	want := e.db.Spent
	e.db.RepoSpend = nil // version predating the per-repository ledger
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		x, err := Open(e.defaults, f, f, e.test)
		if err != nil {
			t.Fatal(err)
		}
		e = x
		if e.db.Spent != want || e.db.RepoSpend[repo] != want {
			t.Fatal("charge lost or duplicated after restart", e.db.RepoSpend)
		}
	}
	defer e.Close()
}

func TestRepoSpendMigration(t *testing.T) {
	today := time.Date(2026, 9, 8, 1, 0, 0, 0, time.UTC)
	previous := today.Add(-24 * time.Hour)
	offset := today.In(time.FixedZone("Pacific", -7*3600))
	e := Engine{db: State{Day: today.Format(time.DateOnly), Spent: 20, RepoSpend: map[string]float64{"Keep/Me": 6, "demo/repo": 1}, Tasks: []*Task{
		{Repo: "demo/repo", Created: previous, Cost: 22, Archived: true, Calls: []CallRecord{{Time: previous, Cost: 20}, {Time: offset, Cost: 2}}},
		{Repo: "Demo/Repo", Created: today, Cost: 3, Calls: []CallRecord{{Time: today, Cost: 1}}},
		{Repo: "retired/project", Created: previous, Updated: today, Cost: 200},
		{Repo: "unknown/history", Cost: 100, Calls: []CallRecord{{Cost: 100}}},
	}}}
	for range 2 {
		if err := e.restoreRepoSpend(); err != nil {
			t.Fatal(err)
		}
		if len(e.db.RepoSpend) != 2 || e.db.RepoSpend["demo/repo"] != 5 || e.db.RepoSpend["keep/me"] != 6 || e.db.Spent != 20 {
			t.Fatal("incorrect UTC migration or double charge", e.db)
		}
	}
	e.db.Spent = 0
	if err := e.restoreRepoSpend(); err != nil || e.db.Spent != 11 {
		t.Fatal("restored global ledger undercounts known charges", err)
	}
}

func TestRepoSpendCorruptBackup(t *testing.T) {
	for _, ledger := range []string{`{"a/b":-1}`, `{"outside":1}`, `{"a/b":1,"A/B":1}`, `{"a/b":1e308,"a/c":1e308}`} {
		raw := `{"mode":"demo","repo_spend":` + ledger + `}`
		if err := CheckState("demo", strings.NewReader(raw)); err == nil {
			t.Fatal("accepted corrupt ledger", ledger)
		}
	}
}
