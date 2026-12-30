package pilot

import (
	"encoding/json"
	"maps"
	"reflect"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

const queueBaseUSD = .129728 // .06 writer + .069728 reviewer in liveHarness

// Each fixture has one waiting task. Read the public projection twice and
// then let the real scheduler decide under exactly the same conditions.
func checkQueueClaim(t *testing.T, e *Engine, task *Task, gate, slot string) Task {
	t.Helper()
	state, revision, pulse := digest(e.db), e.revision(), e.revisionPulse
	loads, ledger := maps.Clone(e.repoLoad), e.AllowanceStatus()
	unchanged := func() {
		t.Helper()
		if digest(e.db) != state || e.revision() != revision || e.revisionPulse != pulse ||
			task.Attempt != 0 || task.reservation != 0 || e.active[task.ID] != nil || e.allowance.claims[task.ID] != nil ||
			!reflect.DeepEqual(e.AllowanceStatus(), ledger) {
			t.Fatalf("%s: changed task, generation or reservations before admission", gate)
		}
	}
	want := queueDiagnosis{Gate: gate, BudgetSlot: slot}
	for range 2 {
		view, err := e.TaskDetail(AdminEntry(), task.ID, "")
		var got queueDiagnosis
		if err != nil || json.Unmarshal(view.Body, &got) != nil || got != want {
			t.Fatalf("dispatch diagnosis %+v, want %+v, error %v", got, want, err)
		}
		if !maps.Equal(e.repoLoad, loads) {
			t.Fatalf("%s: detail replaced the scheduler's repository cache", gate)
		}
		unchanged()
	}
	_, job, ok := e.claim(t.Context())
	if ok {
		t.Cleanup(e.active[job.ID])
	}
	if gate != "ready" {
		if ok {
			t.Fatalf("%s: admitted a blocked task", gate)
		}
		unchanged()
	} else if !ok || job.ID != task.ID || job.Attempt != 1 || task.Status != "running" ||
		len(e.active) != 1 || task.reservation != queueBaseUSD || e.reserved != queueBaseUSD ||
		reservedForTask(e.allowance.claims[task.ID]) != queueBaseUSD {
		t.Fatal("ready task did not claim exactly one worker and its expected reservation")
	}
	return job
}

func TestQueueGateResourceParity(t *testing.T) {
	// The active Issue holds .06 for the writer. All cases also exceed
	// the writer's .07 daily cap until the Issue settles.
	for _, tc := range []struct {
		gate          string
		repoWorkers   int
		repo, global  float64
		differentRepo bool
		blocked       int
	}{
		{"repo_workers", 1, .15, .20, false, 0},
		{"repo_budget", 2, .15, .20, false, 0},
		{"budget", 2, 0, .20, true, 0},
		{"role_budget", 2, 2 * queueBaseUSD, 2 * queueBaseUSD, false, 1},
	} {
		t.Run(tc.gate, func(t *testing.T) {
			e, f := liveHarness(t)
			e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .07}}
			e.cfg.Repos[0].Workers, e.cfg.Repos[0].DailyUSD, e.cfg.Budget = tc.repoWorkers, tc.repo, tc.global
			target := e.cfg.Repos[0]
			if tc.differentRepo {
				target.Name = "demo/second"
				e.cfg.Repos = append(e.cfg.Repos, target)
			}
			if err := e.cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			sub, active, ok := e.claim(t.Context())
			if !ok || active.reservation != queueBaseUSD || e.reserved != queueBaseUSD {
				t.Fatal("missing first dispatch")
			}
			defer e.active[active.ID]()
			if err := e.Create(target.Name, "second", ""); err != nil {
				t.Fatal(err)
			}
			task := e.db.Tasks[0]
			checkQueueClaim(t, e, task, tc.gate, "main")
			if len(f.requested) != 0 || len(e.active) != 1 || len(e.allowance.claims) != 1 {
				t.Fatal("inspection started work or changed the in-flight claim")
			}
			// The role estimate remains visible, but allowance counts only
			// tasks whose first failing gate is the daily role allocation.
			if got := e.AllowanceStatus().Blocked; got != tc.blocked {
				t.Fatalf("first gate %s, role-blocked count %d", tc.gate, got)
			}
			e.work(t.Context(), sub, active)
			if e.find(active.ID).Status != "pr_open" || e.db.Spent <= 0 || e.reserved != 0 || len(f.requested) != 1 {
				t.Fatal("first dispatch did not settle")
			}
			checkQueueClaim(t, e, task, "ready", "")
		})
	}
}

func TestQueueGateFileAndPRParity(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"daily_prs":1}`)
	first := e.db.Tasks[0]
	first.Files = []string{"src/lib/item"}
	sub, active, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("missing first dispatch")
	}
	defer e.active[active.ID]()
	if err := e.Create(first.Repo, "second", ""); err != nil {
		t.Fatal(err)
	}
	task := e.db.Tasks[0]
	task.Next, task.Files = now().Add(time.Hour), []string{"src/lib/item"}
	if err := e.Action(task.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	checkQueueClaim(t, e, task, "task_paused", "")
	if err := e.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	checkQueueClaim(t, e, task, "backoff", "")
	task.Next = now().Add(-time.Hour)
	for _, path := range []string{"src/lib/item", "src/lib", "src/lib/item/sub.go"} {
		task.Files = []string{path}
		checkQueueClaim(t, e, task, "files", "")
	}
	// Releasing the active file also consumes the last PR allowance.
	e.work(t.Context(), sub, active)
	if first.Status != "pr_open" || e.db.PRs != 1 {
		t.Fatal("first job did not publish")
	}
	checkQueueClaim(t, e, task, "pr_limit", "")
	applyPolicy(t, e, `{"daily_prs":2}`)
	checkQueueClaim(t, e, task, "ready", "")
}

func TestQueueGateRouteParity(t *testing.T) {
	e, _ := liveHarness(t)
	task := e.db.Tasks[0]
	const rule = `{"model_routes":[{"source":"issue","main":{"model":"premium","input_per_million_usd":9,"output_per_million_usd":9},"max_attempt_usd":`
	applyPolicy(t, e, rule+`0.129727}]}`)
	checkQueueClaim(t, e, task, "route", "")
	// The raised cap funds only the default route, exactly.
	applyPolicy(t, e, rule+`0.129728}]}`)
	job := checkQueueClaim(t, e, task, "ready", "")
	if job.dispatch.activeRoute != nil || job.routeCap != queueBaseUSD {
		t.Fatal("scheduler did not retain the winning cap on the default route")
	}
}
