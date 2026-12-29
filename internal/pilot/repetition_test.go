package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func repeatStep(t *testing.T, e *Engine, job *Task, want string, count int) {
	t.Helper()
	job.Next = time.Time{}
	if !e.step(t.Context()) || job.Status != want || job.Repetition.Count != count {
		t.Fatalf("attempt %d status=%s count=%d want %s/%d, error=%q", job.Attempt, job.Status, job.Repetition.Count, want, count, job.Error)
	}
}

type changingRefusal struct {
	*recorder
	reason string
}

func (m changingRefusal) Review(ctx context.Context, task agent.Task, p agent.Proposal) (agent.Review, error) {
	result, err := m.recorder.Review(ctx, task, p)
	result.Feedback = m.reason
	return result, err
}

func TestRepeatedReviewRestartAndManualRecovery(t *testing.T) {
	e, f := liveHarness(t)
	f.reject = true
	job := e.db.Tasks[0]
	repeatStep(t, e, job, "queued", 1)
	if job.Repetition.Stage != "review" || !strings.Contains(job.Feedback, "check y") {
		t.Fatal("missing review state")
	}
	for _, info := range []taskPathInfo{job.PathInfo, {}} {
		candidate := *job
		candidate.PathInfo = info
		if e.visibleTaskPaths([]*Task{&candidate})[0].Repetition != (repeatState{}) {
			t.Fatal("private progress visible")
		}
	}
	public, err := e.View()
	if err != nil || bytes.Contains(public, []byte("repeat_failure")) || bytes.Contains(public, []byte(job.Repetition.Signature)) {
		t.Fatal("exposed internal failure fingerprint")
	}
	// Durable state remains authoritative even after bounded history eviction.
	e.db.History = nil
	if err = e.save(); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, changingRefusal{f, "another phrasing of the same review"}, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	job = x.find(job.ID)
	repeatStep(t, x, job, "failed", 0)
	if job.Attempt != 2 || job.Max != 3 || len(f.requested) != 2 || len(f.publications) != 0 || x.reserved != 0 || x.db.Spent != job.Cost ||
		!strings.Contains(job.Error, "连续 2 次") || !strings.Contains(job.Error, "手动重试") || x.step(t.Context()) {
		t.Fatal("did not stop continuation or settle actual usage", job.Error)
	}
	h := attemptList(t, x, job.ID, 1)
	if !strings.Contains(h[0].Failure, "已停止自动重试") || strings.Contains(h[0].Failure, "phrasing") ||
		len(h[0].Failure) > 128 || x.validateState() != nil {
		t.Fatal("invalid history", h[0].Failure)
	}
	if err = x.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	repeatStep(t, x, job, "queued", 1)
	// An identical candidate is tested and reviewed again, not rejected
	// merely because it matches the last failed patch.
	f.reject = false
	repeatStep(t, x, job, "pr_open", 0)
	if len(f.publications) != 1 || len(f.requested) != 4 {
		t.Fatal("manual retry did not recover")
	}
}

func TestRepeatedTestsAndTransientBreaks(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	job.Max = 9
	var run int
	failures := []error{agent.ErrTestFailed, context.DeadlineExceeded, agent.ErrTestFailed, errors.New("Docker test failed"), agent.ErrTestFailed, errors.Join(agent.ErrTestFailed, context.Canceled), agent.ErrTestFailed, agent.ErrTestFailed}
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		err := failures[run]
		run++
		return fmt.Sprintf("changing test output %d", run), err
	}
	for _, n := range []int{1, 0, 1, 0, 1, 0, 1} {
		repeatStep(t, e, job, "queued", n)
	}
	repeatStep(t, e, job, "failed", 0)
	if run != 8 || len(f.requested) != 8 || len(f.publications) != 0 || !strings.Contains(job.Error, "未通过沙箱测试") {
		t.Fatal("test failure misclassified", job.Error)
	}
}

func TestRepeatedFailuresStageSwitchApprovalAndReplay(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	job := e.db.Tasks[0]
	job.Max = 8
	test := e.test
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return "", agent.ErrTestFailed
	}
	repeatStep(t, e, job, "queued", 1)
	e.test = test
	f.reject = true
	repeatStep(t, e, job, "queued", 1)
	f.reject = false
	repeatStep(t, e, job, "awaiting_approval", 0)
	if err := e.Decide(job.ID, job.ApprovalID, "reject", "please revise"); err != nil {
		t.Fatal(err)
	}
	if err := e.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	repeatStep(t, e, job, "awaiting_approval", 0)
	if err := e.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	cost, n := job.Cost, len(f.requested)
	f.loseResponse = true
	repeatStep(t, e, job, "queued", 0)
	f.loseResponse = false
	repeatStep(t, e, job, "pr_open", 0)
	if len(f.requested) != n || job.Cost != cost || len(f.publications) != 2 || e.db.PRs != 1 {
		t.Fatal("changed publication replay or accounting")
	}
}

func TestRepeatedFailureSettingsAndLegacy(t *testing.T) {
	legacy := Workflow{RetryDelay: 7, ManualCI: true}
	b, _ := json.Marshal(legacy)
	if string(b) != `{"retry_delay_seconds":7,"manual_ci":true}` || legacy.repeatLimit() != 2 {
		t.Fatal("legacy deployment fingerprint changed")
	}
	e, f := liveHarness(t)
	for _, v := range []string{"-1", "1", "1.5", "10", `"2"`} {
		if e.UpdateSettings(policyPatch(t, e, `{"workflow":{"repeat_failure_limit":`+v+`}}`)) == nil {
			t.Fatal("accepted invalid limit", v)
		}
	}
	applyPolicy(t, e, `{"workflow":{"repeat_failure_limit":0}}`)
	if e.cfg.Workflow.repeatLimit() != 0 {
		t.Fatal("disabled limit was reset")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if x.cfg.Workflow.repeatLimit() != 0 {
		t.Fatal("disabled limit lost on restart")
	}
	f.reject = true
	job := x.db.Tasks[0]
	repeatStep(t, x, job, "queued", 0)
	repeatStep(t, x, job, "queued", 0)
	repeatStep(t, x, job, "failed", 0)
	if job.Attempt != 3 || strings.Contains(job.Error, "停止自动重试") {
		t.Fatal("disabled guard changed normal retry cap")
	}
	if err = x.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	applyPolicy(t, x, `{"workflow":{"repeat_failure_limit":3}}`)
	repeatStep(t, x, job, "queued", 1)
	repeatStep(t, x, job, "queued", 2)
	if !strings.Contains(job.Logs[len(job.Logs)-1].Message, "连续 2 次") {
		t.Fatal("missing progress log")
	}
	repeatStep(t, x, job, "failed", 0)
	if !strings.Contains(job.Error, "连续 3 次") {
		t.Fatal("configured threshold ignored")
	}
}

func TestRepeatedFailureFingerprintIsolation(t *testing.T) {
	e, _ := liveHarness(t)
	task := *e.db.Tasks[0]
	task.dispatch = &e.cfg
	r := e.cfg.Repos[0]
	a := &reviewRefusal{"A", "text A"}
	b := &reviewRefusal{"B", "text B"}
	roles := rejectingRoles(errors.Join(fmt.Errorf("review: %w", b), a))
	if !slices.Equal(roles, []string{"A", "B"}) {
		t.Fatal("parallel order affected identity")
	}
	for _, err := range []error{errors.New("审查要求修改: text"), context.DeadlineExceeded, errors.Join(a, context.DeadlineExceeded), errors.Join(a, fmt.Errorf("review: %w", errors.New("429")))} {
		if len(rejectingRoles(err)) != 0 {
			t.Fatal("infrastructure or partial verdict counted")
		}
	}
	patch := map[string]string{"src/y": "text", "src/z": strings.Repeat("a", attemptDiffLimit+10)}
	base := repeatedPatch(task, r, "base", patch, "review", roles)
	sign := func(t Task, r Repo, sha string) repeatState { return repeatedPatch(t, r, sha, patch, "review", roles) }
	if base.Signature == "" || base != sign(task, r, "base") || base == sign(task, r, "new") || sign(task, r, "") != (repeatState{}) ||
		base == repeatedPatch(task, r, "base", patch, "review", []string{"A"}) || base == repeatedPatch(task, r, "base", patch, "test", nil) {
		t.Fatal("scope, stage or rejecting roles ignored")
	}
	for _, mutate := range []func(*Task, *Repo){
		func(t *Task, r *Repo) { t.ID = "different" },
		func(t *Task, r *Repo) { t.Repo = "different" },
		func(t *Task, r *Repo) { t.Base = "main2" },
		func(t *Task, r *Repo) { t.Head = "new-pr-head" },
		func(t *Task, r *Repo) { r.Image = "different" },
		func(t *Task, r *Repo) { r.Command = []string{"different"} },
		func(t *Task, r *Repo) { r.ExcludePaths = []string{"secret/"} },
	} {
		copyTask, repo := task, r
		mutate(&copyTask, &repo)
		if base == sign(copyTask, repo, "base") {
			t.Fatal("different work shared failure signature")
		}
	}
	patch["src/z"] += "!"
	if base == sign(task, r, "base") {
		t.Fatal("comparison used truncated diff")
	}
}

type partialRefusal struct {
	*recorder
	calls atomic.Int32
}

func (m *partialRefusal) Review(ctx context.Context, task agent.Task, p agent.Proposal) (agent.Review, error) {
	if m.calls.Add(1)%2 == 0 {
		return agent.Review{}, context.DeadlineExceeded
	}
	return m.recorder.Review(ctx, task, p)
}

func TestRepeatedFailuresMixedParallelVerdict(t *testing.T) {
	e, f := liveHarness(t)
	f.reject = true
	job := e.db.Tasks[0]
	job.Max = 6
	repeatStep(t, e, job, "queued", 1)
	applyPolicy(t, e, `{"agents":{"specialists":[{"name":"Extra","stage":"review","parallel":true,"enabled":true}]}}`)
	m := &partialRefusal{recorder: f}
	e.models = m
	repeatStep(t, e, job, "queued", 0)
	repeatStep(t, e, job, "queued", 0)
	if m.calls.Load() != 4 || len(f.publications) > 0 {
		t.Fatal("mixed parallel response incorrectly accepted or short-circuited")
	}
	e.models = f
	repeatStep(t, e, job, "queued", 1)
	repeatStep(t, e, job, "failed", 0)
	if !strings.Contains(job.Error, "已停止自动重试") {
		t.Fatal("repeated full refusal did not stop retries")
	}
}

func TestRepeatedFailuresRejectCorruptState(t *testing.T) {
	e, f := liveHarness(t)
	f.reject = true
	job := e.db.Tasks[0]
	repeatStep(t, e, job, "queued", 1)
	if err := e.validateState(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Task){
		func(t *Task) { t.Repetition.Count = 0 },
		func(t *Task) { t.Repetition.Count = 2 },
		func(t *Task) { t.Repetition.Signature = "not-a-digest" },
		func(t *Task) { t.Repetition.Stage = "publishing" },
		func(t *Task) { t.Status = "pr_open" },
	} {
		candidate := *job
		mutate(&candidate)
		if candidate.Repetition.valid(&candidate) {
			t.Fatal("accepted invalid chain")
		}
	}
	if err := e.Action(job.ID, "cancel"); err != nil || job.Repetition != (repeatState{}) {
		t.Fatal("cancel retained stale state")
	}
}
