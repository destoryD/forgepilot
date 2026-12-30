package pilot

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestBusyFilesMatchActiveChecks(t *testing.T) {
	c := Defaults()
	c.Repos = []Repo{{Name: "demo/checkout", Workers: 2, DailyUSD: 3}, {Name: "demo/other"}}
	e := &Engine{cfg: c, active: map[string]context.CancelFunc{}}
	e.db.Tasks = []*Task{
		{ID: "1", Repo: "demo/checkout", Status: "running", Files: []string{"src/a/b/c", "src/y", "src/文档.md"}, reservation: .5},
		{ID: "2", Repo: "DEMO/Checkout", Status: "testing", Files: []string{"src/a", "src/Y"}},
		{ID: "3", Repo: "demo/checkout", Status: "publishing", Files: []string{"src/a/d", "src/y/z"}, reservation: .25},
		{ID: "4", Repo: "demo/other", Status: "running", Files: []string{"src/a/b", "src/else"}},
		{ID: "5", Repo: "old/project", Status: "running", Files: []string{"src/f"}},
		{ID: "6", Repo: "demo/checkout", Status: "running"},
	}
	for mask := range 1 << len(e.db.Tasks) {
		clear(e.active)
		for i, task := range e.db.Tasks {
			if mask&(1<<i) != 0 {
				e.active[task.ID] = func() {}
			}
		}
		busy := busyFiles{}
		if load := e.repoLoadWithFiles(busy); !maps.Equal(load, e.currentRepoLoad()) {
			t.Fatal("indexing changed repository limits or reservations", mask, load)
		}
		for _, repo := range []string{"demo/checkout", "DEMO/Checkout", "DEMo/checKout", "demo/other", "old/project", "no/jobs"} {
			for _, files := range [][]string{
				nil, {"src"}, {"src/a"}, {"src/ab"}, {"src/a/b"}, {"src/a/b/c"}, {"src/a/b/c/d"},
				{"src/a/b/d"}, {"src/a/d"}, {"src/a/e"}, {"src/a.go"}, {"src/y"}, {"src/Y"}, {"src/y.go"},
				{"src/y/z/q"}, {"src/f"}, {"src/else"}, {"SRC/a"}, {"docs/x", "src/文档.md"},
			} {
				q := &Task{ID: "future", Repo: repo, Files: files}
				if got, want := busy.conflicts(q), e.busy(q, files); got != want {
					t.Fatalf("active=%b repo=%q files=%q conflict=%v want=%v", mask, repo, files, got, want)
				}
			}
		}
	}
}

func TestBusyFilesRefreshBetweenQueueScans(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Workers = 2
	e.cfg.Team = &AgentTeam{Main: agent.Profile{DailyUSD: .06}}
	active := e.db.Tasks[0]
	active.Files = []string{"src/a"}
	if _, _, ok := e.claim(t.Context()); !ok {
		t.Fatal("first claim")
	}
	defer e.active[active.ID]()
	if err := e.Create(active.Repo, "queued", ""); err != nil {
		t.Fatal(err)
	}
	q := e.db.Tasks[0]
	q.Files = []string{"src/a/b.go"}
	if e.busy(active, active.Files) || e.AllowanceStatus().Blocked != 0 {
		t.Fatal("a file conflict should precede the daily limit and exclude the owner")
	}
	active.Files = []string{"src/a/c.go"}
	if e.AllowanceStatus().Blocked != 1 {
		t.Fatal("a sibling file should reach the daily role check")
	}
	e.cfg.Team.Main.DailyUSD = .12
	q.Files = []string{"src/a"}
	if _, _, ok := e.claim(t.Context()); ok || q.Status != "queued" || q.Attempt != 0 {
		t.Fatal("claimed a parent of an active path")
	}
	active.Files = nil
	if _, job, ok := e.claim(t.Context()); !ok || job.ID != q.ID {
		t.Fatal("stale file conflict after active paths changed")
	}
	e.active[q.ID]()
}

// Keep one worker free. Every queued task reaches the path check and the
// daily role limit prevents dispatch, so neither benchmark writes a volume.
func BenchmarkBusyLargeQueue(b *testing.B) {
	const active, queued = 63, 10000
	c := Defaults()
	c.Mode, c.Workers, c.Budget, c.InputPrice, c.OutputPrice = "live", 64, 20, 1, 1
	c.Repos = []Repo{{Name: "demo/checkout"}}
	c.Team = &AgentTeam{Main: agent.Profile{DailyUSD: active * .06}}
	e := &Engine{cfg: c, db: State{Day: now().Format(time.DateOnly), Mode: "live"}, active: map[string]context.CancelFunc{}}
	for i := range active + queued {
		t := &Task{ID: fmt.Sprintf("%016x", i), Repo: c.Repos[0].Name, Source: "manual", Status: "queued"}
		for j := range 5 {
			t.Files = append(t.Files, fmt.Sprintf("src/%08d/%02d.go", i, j))
		}
		if i < active {
			t.Status = "running"
			e.active[t.ID] = func() {}
			if ok, slot := e.reserveRoles(t, c); !ok || slot != "" {
				b.Fatal("active job rejected", i)
			}
			for _, hold := range e.allowance.claims[t.ID] {
				t.reservation += hold.remaining
			}
			e.reserved += t.reservation
		}
		e.db.Tasks = append(e.db.Tasks, t)
	}
	b.Run("Claim", func(b *testing.B) {
		for b.Loop() {
			if _, _, ok := e.claim(b.Context()); ok {
				b.Fatal("unexpected dispatch")
			}
		}
	})
	b.Run("Allowance", func(b *testing.B) {
		for b.Loop() {
			if got := e.AllowanceStatus(); got.Blocked != queued || got.Running != active {
				b.Fatal(got)
			}
		}
	})
}
