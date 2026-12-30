package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestSummarySnapshotRedaction(t *testing.T) {
	e := offline(t)
	active, hidden, other := queryFixture(1, now()), queryFixture(2, now()), queryFixture(3, now())
	active.Title, active.PR = "token=private-title", "https://private-pr@github.com/demo/checkout/pull/1"
	active.Labels, active.DependsOn = []string{"safe", "fp1_private_label_value", "billing"}, []string{"prior"}
	hidden.Files, hidden.Labels = []string{"src/private/order.go"}, []string{"restricted"}
	hidden.PR, hidden.ReviewSource = "https://github.com/demo/checkout/pull/2", 1
	other.Repo = "demo/other"
	e.cfg.Repos = []Repo{
		{Name: active.Repo, Base: "main", ExcludePaths: []string{"src/private/"}},
		{Name: other.Repo, Base: "main"},
	}
	e.db.Tasks = []*Task{active, hidden, other}
	actor := AccessEntry{ID: "scope", Role: "viewer", Scope: "selected", Repositories: []string{active.Repo}}
	labels := active.Labels
	before, err := e.StateView(actor, "summary", "")
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	snap := e.summaryLocked(actor)
	e.mu.Unlock()
	if snap.dashboardView.Tasks != nil || len(snap.Tasks) != 2 || snap.Tasks[1].Title != hiddenTaskTitle ||
		snap.Tasks[1].PR != "" || snap.Tasks[1].Labels != nil || snap.Tasks[1].ReviewSource != 0 {
		t.Fatal("repository or path filtering left the lock")
	}
	// A writer can publish a different generation before text redaction.
	e.mu.Lock()
	active.Title, active.PR = "new title", "https://github.com/demo/checkout/pull/3"
	active.Labels, active.DependsOn = []string{"new"}, nil
	e.cfg.Repos[0].ExcludePaths = nil
	e.invalidateView()
	e.mu.Unlock()

	snap.redactText()
	row := snap.Tasks[0]
	if row.Title != privateText || row.PR != "" || !slices.Equal(row.Labels, []string{"safe", "billing"}) ||
		!slices.Equal(row.DependsOn, []string{"prior"}) || !slices.Equal(labels, []string{"safe", "fp1_private_label_value", "billing"}) {
		t.Fatal("redaction changed shared data or read a later generation")
	}
	got, err := json.Marshal(snap)
	if err != nil || !bytes.Equal(got, before.Body) {
		t.Fatal("public summary differs from the captured generation", err)
	}
}

// Measure capture alone. BenchmarkTaskViews covers complete responses.
func BenchmarkSummaryLock(b *testing.B) {
	cfg := Defaults()
	cfg.Mode, cfg.Model, cfg.InputPrice, cfg.OutputPrice = "live", "example", 1, 1
	for i := range 4 {
		cfg.Repos = append(cfg.Repos, Repo{Name: fmt.Sprintf("demo/repo-%d", i), Base: "main", Paths: []string{"src/"}, ExcludePaths: []string{"src/private/"}})
	}
	at := now()
	e := &Engine{cfg: cfg, db: State{Mode: cfg.Mode, Day: at.Format(time.DateOnly), Tasks: make([]*Task, 10000)}}
	for i := range e.db.Tasks {
		task := queryFixture(i+1, at)
		task.Repo = cfg.Repos[i%4].Name
		task.Title = fmt.Sprintf("Validate checkout amount and handle retries for order %d", i+1)
		task.Files = []string{"src/checkout.go"}
		if i%5 == 0 {
			task.Labels = []string{"backend", "billing"}
		}
		if i%19 == 0 {
			task.Files = []string{"src/private/internal.go"}
		}
		if i%10 != 0 {
			task.Status, task.Archived, task.Attempt = "merged", i%5 != 1, 1
			task.Number, task.PathInfo.Published = i+1, task.Files
			task.PR = fmt.Sprintf("https://github.com/%s/pull/%d", task.Repo, task.Number)
			if !task.Archived {
				task.Status = "pr_open"
			}
		}
		e.db.Tasks[i] = task
	}
	scoped := AccessEntry{ID: "scope", Role: "viewer", Scope: "selected", Repositories: []string{cfg.Repos[0].Name, cfg.Repos[1].Name}}
	for _, actor := range []AccessEntry{AdminEntry(), scoped} {
		b.Run(actor.Scope, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e.mu.Lock()
				snap := e.summaryLocked(actor)
				e.mu.Unlock()
				runtime.KeepAlive(snap)
			}
		})
	}
}
