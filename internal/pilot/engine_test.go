package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func offline(t *testing.T) *Engine {
	t.Helper()
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	e.delay = 0
	return e
}
func TestDemoScanPersist(t *testing.T) {
	e := offline(t)
	if _, err := Open(e.cfg, nil, nil, nil); err == nil {
		t.Fatal("second process shared state")
	}
	for _, count := range []int{3, 0} {
		n, err := e.Scan(t.Context(), "")
		if err != nil || n != count {
			t.Fatal(n, err)
		}
	}
	if err := e.Pause(true); err != nil || e.step(t.Context()) {
		t.Fatal("pause")
	}
	e.Pause(false)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e.step(t.Context()) {
				if _, err := e.View(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	for _, x := range e.db.Tasks {
		if x.Status != "pr_open" || x.Diff == "" || x.PR != "" || x.Attempt != 1 {
			t.Fatalf("%+v", x)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if n, err := restored.Scan(t.Context(), ""); err != nil || n != 0 || restored.db.PRs != 3 {
		t.Fatal(restored.db, err)
	}
}

func TestCrashRecovery(t *testing.T) {
	e := offline(t)
	e.Create("demo/checkout", "demo", "")
	_, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("not claimed")
	}
	e.active[job.ID]()
	e.Close()
	x, err := Open(e.cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	x.delay = 0
	if !x.step(t.Context()) || x.db.Tasks[0].Attempt != 2 {
		t.Fatal(x.db)
	}
}
func TestCancelAndLimits(t *testing.T) {
	e := offline(t)
	e.cfg.Daily = 2
	if err := e.Create("other/repo", "test", ""); err == nil {
		t.Fatal("accepted unconfigured repo")
	}
	e.Create("demo/checkout", "one", "")
	if err := e.Create("demo/checkout", "ONE", ""); err != duplicate {
		t.Fatal(err)
	}
	e.delay = time.Minute
	done := make(chan bool, 1)
	go func() { done <- e.step(t.Context()) }()
	deadline := time.Now().Add(time.Second * 3)
	for {
		e.mu.Lock()
		n := len(e.active)
		id := e.db.Tasks[0].ID
		e.mu.Unlock()
		if n > 0 {
			if err := e.Action(id, "cancel"); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not started")
		}
		time.Sleep(time.Millisecond)
	}
	if !<-done || e.db.Tasks[0].Status != "cancelled" || e.db.PRs != 0 {
		t.Fatal("cancellation")
	}
	e.Create("demo/checkout", "two", "")
	if err := e.Create("demo/checkout", "three", ""); err != quota {
		t.Fatal(err)
	}
}
func TestConfigAndPolicy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cfg.json")
	os.WriteFile(file, []byte(`{"workers":2,"typo":true}`), 0600)
	if _, err := ReadConfig(file); err == nil {
		t.Fatal("typo")
	}
	cfg, _ := ReadConfig("")
	r := cfg.Repos[0]
	for _, bad := range []string{"checkout/../.git/x", "checkout/.env", "checkout/a\\b", "checkout/Dockerfile", "bad/x", "checkout/private.key", "checkout/pkg/.github/action.yml", "checkout/.hidden/a", "checkout/go.mod"} {
		if _, err := checkPatch(cfg, r, nil, map[string]string{bad: "a"}); err == nil {
			t.Error(bad)
		}
	}
	if _, err := checkPatch(cfg, r, nil, map[string]string{"checkout/x": strings.Repeat("x\n", 301)}); err == nil {
		t.Error("line cap")
	}
	if n, d := changes("old\nx\ny\n", "new\nx\nz\n"); n != 4 || !strings.Contains(d, "+new") {
		t.Error(n, d)
	}
}

type recorder struct {
	issueTitle, issueBody string
	requested             []agent.Task
	publications          []forge.Publication
	status                forge.Status
	reject, loseResponse  bool
}

func (f *recorder) BaseFailure(context.Context, string, string) (string, string, error) {
	return "abc123", "lint failed", nil
}
func TestCIScanner(t *testing.T) {
	e, _ := liveHarness(t)
	e.cfg.Scanners = []string{"ci"}
	for _, count := range []int{1, 0} {
		if n, err := e.Scan(t.Context(), "ci"); n != count || err != nil {
			t.Fatal(n, err)
		}
	}
	if !strings.Contains(e.db.Tasks[0].Description, "lint failed") {
		t.Fatal("no CI details")
	}
}
func (f *recorder) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	return forge.Snapshot{SHA: "base", Files: map[string]string{"src/y": "old"}}, nil
}
func (f *recorder) Issues(context.Context, string, string) ([]forge.Issue, error) {
	body := f.issueBody
	if body == "" {
		body = "expected behavior"
	}
	title := f.issueTitle
	if title == "" {
		title = "fix y"
	}
	return []forge.Issue{{Number: 9, Title: title, Body: body}}, nil
}
func (f *recorder) CheckIssue(ctx context.Context, repo, label string, number int) (forge.Issue, error) {
	items, _ := f.Issues(ctx, repo, label)
	if number != items[0].Number {
		return forge.Issue{}, forge.ErrIssueChanged
	}
	return items[0], nil
}
func (f *recorder) Status(context.Context, string, int) (forge.Status, error) { return f.status, nil }
func taskSignal(t *Task, state, feedback string) forge.Status {
	return forge.Status{RepoID: 17, PRID: 123, State: state, Feedback: feedback, HeadSHA: t.Head, HeadRef: t.Branch, BaseRef: t.Base, BaseSHA: "base"}
}
func (f *recorder) PublishTracked(_ context.Context, p forge.Publication, _ forge.PublicationProof, _ func(forge.PublicationProof) error) (forge.Pull, error) {
	f.publications = append(f.publications, p)
	if f.loseResponse {
		return forge.Pull{}, errors.New("transport interrupted")
	}
	return forge.Pull{RepoID: 17, PRID: 123, URL: "https://github.com/demo/checkout/pull/9", Number: 9, HeadSHA: "head"}, nil
}
func (f *recorder) Propose(ctx context.Context, x agent.Task) (agent.Proposal, error) {
	f.requested = append(f.requested, x)
	return agent.Proposal{Changes: map[string]string{"src/y": "new"}, Summary: "fixed", Usage: agent.Usage{Input: 100}}, nil
}
func (f *recorder) Review(context.Context, agent.Task, agent.Proposal) (agent.Review, error) {
	return agent.Review{Approved: !f.reject, Feedback: "check y", Usage: agent.Usage{Output: 50}}, nil
}
func liveHarness(t *testing.T) (*Engine, *recorder) {
	cfg := Defaults()
	cfg.Mode = "live"
	cfg.Model = "test"
	cfg.Endpoint = "https://example.invalid/v1"
	cfg.InputPrice = 1
	cfg.OutputPrice = 1
	cfg.Repos = []Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "demo", Command: []string{"check"}}}
	cfg.Data = t.TempDir()
	f := &recorder{}
	e, err := Open(cfg, f, f, func(_ context.Context, image string, cmd []string, files map[string]string) (string, error) {
		if files["src/y"] != "new" || image != "demo" || cmd[0] != "check" {
			t.Fatal("test input")
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	return e, f
}
func TestReviewAndFeedback(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	ctx := t.Context()
	f.reject = true
	e.step(ctx)
	if job.Status != "queued" || len(f.publications) != 0 || job.Cost <= 0 {
		t.Fatal(job)
	}
	f.reject = false
	job.Next = time.Time{}
	e.step(ctx)
	if !strings.Contains(f.requested[1].Feedback, "check y") || job.Status != "pr_open" || f.publications[0].Original["src/y"] != "old" {
		t.Fatal(job)
	}
	f.status = taskSignal(job, "failed", "CI broke")
	e.poll(ctx)
	job.Next = time.Time{}
	e.step(ctx)
	if !strings.Contains(f.requested[2].Feedback, "CI broke") || f.publications[1].ExpectedHead != "head" || f.publications[0].Branch != f.publications[1].Branch || e.db.PRs != 1 {
		t.Fatal("unstable PR")
	}
	f.status = forge.Status{RepoID: 17, PRID: 123, State: "merged", HeadSHA: job.Head, BaseRef: job.Base, HeadRef: job.Branch}
	e.poll(ctx)
	if job.Status != "merged" {
		t.Fatal(job)
	}
}
func TestPublishReplay(t *testing.T) {
	e, f := liveHarness(t)
	f.loseResponse = true
	e.step(t.Context())
	b, _ := e.View()
	if strings.Contains(string(b), "\"pending\"") {
		t.Fatal("exposed private publication")
	}
	e.Close()
	x, err := Open(e.cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	f.loseResponse = false
	x.db.Tasks[0].Next = time.Time{}
	x.step(t.Context())
	a, _ := json.Marshal(f.publications[0])
	b, _ = json.Marshal(f.publications[1])
	if string(a) != string(b) || len(f.requested) != 1 || len(x.db.Pending) != 0 {
		t.Fatal("changed publication")
	}
	f.status = taskSignal(x.db.Tasks[0], "open", "")
	f.status.HeadSHA = "external"
	x.poll(t.Context())
	if x.db.Tasks[0].Status != "failed" {
		t.Fatal("external update not fenced")
	}
}
func TestBudgetAndBlockedTest(t *testing.T) {
	e, f := liveHarness(t)
	e.cfg.Budget = 0.01
	if e.step(t.Context()) || len(f.requested) > 0 {
		t.Fatal("exceeded budget")
	}
	e.cfg.Budget = 10
	e.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return "broken", errors.New("failed")
	}
	job := e.db.Tasks[0]
	job.Max = 1
	e.step(t.Context())
	if len(f.publications) != 0 || job.Status != "failed" {
		t.Fatal("bad test accepted")
	}
	if err := e.Action(job.ID, "retry"); err != nil || !strings.Contains(job.Feedback, "broken") {
		t.Fatal(err)
	}
}
