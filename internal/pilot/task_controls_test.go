package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func taskControls(t *testing.T, e *Engine, id string) []string {
	t.Helper()
	b, err := e.View()
	if err != nil {
		t.Fatal(err)
	}
	var state struct{ Actions map[string][]string }
	if err = json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	return state.Actions[id]
}

func TestTaskPauseRespectsDelayPriorityAndRestart(t *testing.T) {
	e := offline(t)
	a, b, c := addManual(t, e, "first"), addManual(t, e, "second"), addManual(t, e, "third")
	deadline := now().Add(time.Hour)
	b.Next = deadline
	if err := e.Action(b.ID, "prioritize"); err != nil {
		t.Fatal(err)
	}
	old := taskControls(t, e, b.ID)
	if !slices.Contains(old, "pause") || slices.Contains(old, "resume") {
		t.Fatal("wrong controls", old)
	}
	if err := e.Action(a.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	stamp := a.Updated
	ids := []string{a.ID, b.ID}
	if err := e.Batch(ids, "pause"); err != nil {
		t.Fatal(err)
	}
	rev, _ := e.Changes()
	if err := e.Batch(ids, "pause"); err != nil {
		t.Fatal(err)
	}
	if after, _ := e.Changes(); rev != after || !a.Updated.Equal(stamp) {
		t.Fatal("duplicate pause rewrote task")
	}
	paused := taskControls(t, e, b.ID)
	if !slices.Contains(paused, "resume") || slices.Contains(paused, "pause") || slices.Contains(paused, "prioritize") {
		t.Fatal("wrong paused actions", paused)
	}
	for _, action := range []string{"prioritize", "archive", "retry"} {
		if e.Action(b.ID, action) == nil {
			t.Fatal("paused state bypassed", action)
		}
	}
	if err := e.Create(a.Repo, a.Title, ""); !errors.Is(err, duplicate) {
		t.Fatal("lost deduplication", err)
	}
	if !e.step(t.Context()) || c.Attempt != 1 || e.step(t.Context()) || b.Attempt != 0 || a.Attempt != 0 {
		t.Fatal("paused task claimed or stalled others")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	x.delay = 0
	a, b = x.find(a.ID), x.find(b.ID)
	if !a.Paused || !b.Paused || !b.Prioritized || !b.Next.Equal(deadline) || x.step(t.Context()) {
		t.Fatal("pause lost on restart")
	}
	x.cfg.Disabled = []string{a.Repo}
	if x.Batch(ids, "resume") == nil || !a.Paused || !b.Paused {
		t.Fatal("disabled repository resumed")
	}
	x.cfg.Disabled = nil
	if x.Pause(true) != nil || x.Batch(ids, "resume") != nil || x.step(t.Context()) {
		t.Fatal("global pause bypassed")
	}
	rev, _ = x.Changes()
	if err = x.Batch(ids, "resume"); err != nil {
		t.Fatal(err)
	}
	if after, _ := x.Changes(); rev != after {
		t.Fatal("duplicate resume rewrote state")
	}
	if x.Pause(false) != nil || !x.step(t.Context()) || a.Attempt != 1 || x.step(t.Context()) || !b.Next.Equal(deadline) || !b.Prioritized {
		t.Fatal("delay or priority lost")
	}
	b.Next = time.Time{}
	if !x.step(t.Context()) || b.Attempt != 1 || b.Paused {
		t.Fatal("resumed task stuck")
	}
}

func TestTaskPauseDependenciesAndCancellation(t *testing.T) {
	e := offline(t)
	plan := goalPlan()
	plan.Steps = []GoalStep{{Title: "root"}, {Title: "child", DependsOn: []int{1}}}
	if _, _, err := e.CreateGoal(plan); err != nil {
		t.Fatal(err)
	}
	steps := e.GoalBoard().Goals[0].Steps
	parent, child := e.find(steps[0].ID), e.find(steps[1].ID)
	if err := e.Batch([]string{parent.ID, child.ID}, "pause"); err != nil {
		t.Fatal(err)
	}
	steps = e.GoalBoard().Goals[0].Steps
	if !steps[0].Paused || !steps[1].Paused || !steps[1].Waiting || e.step(t.Context()) {
		t.Fatal("missing goal pause state")
	}
	if e.Action(child.ID, "resume") != nil || e.step(t.Context()) {
		t.Fatal("dependency bypassed")
	}
	if e.Action(parent.ID, "cancel") != nil || parent.Paused || parent.Status != "cancelled" || e.step(t.Context()) || e.GoalBoard().Goals[0].Blocked != 2 {
		t.Fatal("cancelled dependency released child")
	}
	if e.Action(parent.ID, "retry") != nil || !e.step(t.Context()) || !e.step(t.Context()) || child.Attempt != 1 {
		t.Fatal("retry failed")
	}
	if err := e.validateState(); err != nil {
		t.Fatal(err)
	}
}

type controlsForge struct {
	*recorder
	beforePublish func(context.Context)
}

func (f controlsForge) PublishTracked(ctx context.Context, p forge.Publication, proof forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
	f.beforePublish(ctx)
	return f.recorder.PublishTracked(ctx, p, proof, save)
}

func TestTaskPausePreservesApprovalAndPublication(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" {
		t.Fatal(job.Status)
	}
	approval, journal, updated := job.ApprovalID, job.JournalDigest, job.Updated
	if e.Action(job.ID, "pause") == nil || e.Action(job.ID, "resume") == nil {
		t.Fatal("changed approval state")
	}
	if err := e.SetTaskLabels(job.ID, []string{"待复核"}); err != nil {
		t.Fatal(err)
	}
	if job.Updated != updated || job.ApprovalID != approval || job.JournalDigest != journal || e.Decide(job.ID, approval, "approve", "") != nil {
		t.Fatal("label invalidated approval")
	}
	if e.Action(job.ID, "pause") != nil || e.Action(job.ID, "cancel") == nil || e.step(t.Context()) || len(f.publications) != 0 {
		t.Fatal("pending approval lost")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	job = x.find(job.ID)
	if !job.Paused || job.JournalDigest != journal || !slices.Equal(job.Labels, []string{"待复核"}) || x.step(t.Context()) {
		t.Fatal("journal not recoverable")
	}
	if err = x.Action(job.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	x.forge = controlsForge{f, func(ctx context.Context) {
		if job.Status != "publishing" || x.Action(job.ID, "pause") == nil || x.Action(job.ID, "resume") == nil || x.Action(job.ID, "cancel") == nil || ctx.Err() != nil {
			t.Fatal("publication interrupted")
		}
		if err := x.SetTaskLabels(job.ID, []string{"发布中"}); err != nil {
			t.Fatal(err)
		}
	}}
	if !x.step(t.Context()) || len(f.requested) != 1 || len(f.publications) != 1 || digest(f.publications[0]) != journal || job.Status != "pr_open" || !slices.Equal(job.Labels, []string{"发布中"}) {
		t.Fatal("publication mutated or repeated")
	}
}

func TestTaskPauseAtomicBatchAndDuplicates(t *testing.T) {
	e := offline(t)
	a, b := addManual(t, e, "a"), addManual(t, e, "b")
	sub, job, ok := e.claim(t.Context())
	if !ok || job.ID != a.ID {
		t.Fatal("claim failed")
	}
	for _, ids := range [][]string{{b.ID, a.ID}, {b.ID, "missing"}, {b.ID, b.ID}, {b.ID, ""}, make([]string, 201)} {
		if e.Batch(ids, "pause") == nil || b.Paused || a.Paused || sub.Err() != nil {
			t.Fatal("partial batch mutation")
		}
	}
	before := len(b.Logs)
	done := make(chan error, 12)
	for i := 0; i < cap(done); i++ {
		go func() { done <- e.Action(b.ID, "pause") }()
	}
	for i := 0; i < cap(done); i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if !b.Paused || len(b.Logs) != before+1 || e.Batch([]string{b.ID, a.ID}, "resume") == nil || !b.Paused {
		t.Fatal("duplicate request or invalid resume")
	}
	e.work(t.Context(), sub, job)
	if e.step(t.Context()) {
		t.Fatal("paused task claimed")
	}
}

func TestTaskLabelsValidationAndReplacement(t *testing.T) {
	e := offline(t)
	task := addManual(t, e, "labelled")
	labels := []string{"  P1  ", "中文 标记", "C++", "team:qa/a_b.c-d", "e\u0301", strings.Repeat("程", 24)}
	if err := e.SetTaskLabels(task.ID, labels); err != nil {
		t.Fatal(err)
	}
	labels[0] = "changed"
	if task.Labels[0] != "P1" {
		t.Fatal("untrimmed or aliased labels")
	}
	rev, _ := e.Changes()
	if err := e.SetTaskLabels(task.ID, slices.Clone(task.Labels)); err != nil {
		t.Fatal(err)
	}
	if after, _ := e.Changes(); rev != after {
		t.Fatal("duplicate labels rewrote state")
	}
	for _, invalid := range [][]string{nil, {""}, {"  "}, {"A", " a "}, {"a\n"}, {"\ttext"}, {"<code>"}, {"hidden\u202e"}, {string([]byte{0xff})}, {strings.Repeat("长", 25)}, make([]string, 13)} {
		if e.SetTaskLabels(task.ID, invalid) == nil || task.Labels[0] != "P1" {
			t.Fatal("accepted invalid labels", invalid)
		}
	}
	if e.SetTaskLabels("missing", []string{}) == nil || e.Action(task.ID, "cancel") != nil || e.Action(task.ID, "archive") != nil || e.SetTaskLabels(task.ID, []string{}) == nil {
		t.Fatal("edited missing or archived task")
	}
	if e.Action(task.ID, "restore") != nil || e.SetTaskLabels(task.ID, []string{}) != nil || len(task.Labels) != 0 {
		t.Fatal("explicit clear failed")
	}
}

func TestTaskControlPersistenceGuards(t *testing.T) {
	e := offline(t)
	task := addManual(t, e, "backup")
	check := func() error {
		b, err := json.Marshal(e.db)
		if err != nil {
			t.Fatal(err)
		}
		return CheckState("demo", bytes.NewReader(b))
	}
	task.Paused = true
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"running", "testing", "reviewing", "publishing", "failed", "cancelled", "merged"} {
		task.Status = status
		if check() == nil {
			t.Fatal("invalid paused task accepted", status)
		}
	}
	task.Status = "queued"
	task.Archived = true
	if check() == nil {
		t.Fatal("archived pause accepted")
	}
	task.Archived = false
	for _, labels := range [][]string{{"trim "}, {"duplicate", "DUPLICATE"}, {"bad\nlabel"}} {
		task.Labels = labels
		if check() == nil {
			t.Fatal("invalid persisted labels accepted")
		}
	}
	for _, action := range []string{"pause", "resume", "labels"} {
		t.Run(action, func(t *testing.T) {
			e := offline(t)
			a, b := addManual(t, e, "a"), addManual(t, e, "b")
			a.Paused, b.Paused = action == "resume", action == "resume"
			a.Labels = []string{"old"}
			before, _ := json.Marshal(e.db.Tasks)
			e.path = filepath.Join(t.TempDir(), "missing", "state.json")
			var err error
			if action == "labels" {
				err = e.SetTaskLabels(a.ID, []string{"new"})
			} else {
				err = e.Batch([]string{a.ID, b.ID}, action)
			}
			after, _ := json.Marshal(e.db.Tasks)
			if err == nil || !bytes.Equal(before, after) || !e.db.Paused {
				t.Fatal("failed write survived")
			}
		})
	}
}
