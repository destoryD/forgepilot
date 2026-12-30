package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Exercise persisted JSON settings and real dispatch. All model responses,
// repository operations and sandbox commands are local doubles.
func runtimePolicyRepos(t *testing.T) (*Engine, *recorder) {
	t.Helper()
	cfg := Defaults()
	cfg.Mode, cfg.Model, cfg.Endpoint, cfg.Data = "live", "test", "https://runtime.invalid/v1", t.TempDir()
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{"demo/checkout", "demo/cart", "demo/neutral"} {
		cfg.Repos = append(cfg.Repos, Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "demo", Command: []string{"check"}})
	}
	f := &recorder{}
	e, err := Open(cfg, f, f, func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if files["src/y"] != "new" {
			return "", errors.New("wrong patch")
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	for _, repo := range cfg.Repos {
		if err := e.Create(repo.Name, repo.Name, "task-only"); err != nil {
			t.Fatal(err)
		}
	}
	return e, f
}

func TestRepoPolicyRuntimePromptDispatch(t *testing.T) {
	e, f := runtimePolicyRepos(t)
	templates := func(rev string) string {
		return fmt.Sprintf(`[{"id":"shared","name":"metadata-only","body":"guide-team"},
		{"id":"write","name":"code","body":"guide-%s-code"},
		{"id":"check","name":"review","body":"guide-%s-review"}]`, rev, rev)
	}
	applyPolicy(t, e, `{"prompt_templates":`+templates("old")+`,
	"agents":{
		"main":{"model":"writer","prompt_template":"shared","prompt":"hand-code","fallback":{"model":"writer-backup"}},
		"repair":{"enabled":true,"model":"fix","prompt_template":"shared","prompt":"hand-fix","fallback":{"model":"fix-backup"}},
		"reviewer":{"model":"judge","prompt_template":"shared","prompt":"hand-review","fallback":{"model":"judge-backup"}},
		"planner":{"enabled":true,"model":"planner","prompt_template":"shared","prompt":"hand-plan"},
		"specialists":[{"name":"peer","stage":"review","model":"peer","enabled":true,"parallel":true,"prompt_template":"shared","prompt":"hand-peer"}]
	},
	"model_routes":[{"repo":"demo/checkout","main":{"model":"routed"},"reviewer":{"model":"routed-judge"}}],
	"repo_policies":[
		{"repo":"demo/checkout","code_prompt_template":"write","review_prompt_template":"check"},
		{"repo":"demo/cart","code_prompt_template":"shared","review_prompt_template":"shared"}
	]}`)
	type trace struct {
		task, model string
		repair      bool
	}
	var mu sync.Mutex
	seen := map[trace][]string{}
	entered, release := make(chan struct{}), make(chan struct{})
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		var msg struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		var task struct{ Title, Feedback string }
		if r.Method != "POST" || r.URL.String() != "https://runtime.invalid/v1/chat/completions" ||
			json.NewDecoder(r.Body).Decode(&msg) != nil || len(msg.Messages) != 2 || msg.Messages[0].Role != "system" || msg.Messages[1].Role != "user" ||
			json.Unmarshal([]byte(msg.Messages[1].Content), &task) != nil {
			return nil, errors.New("wrong model request")
		}
		key := trace{task.Title, msg.Model, task.Feedback != ""}
		system, user := msg.Messages[0].Content, msg.Messages[1].Content
		if strings.Contains(system, "task-only") || strings.Contains(system, "metadata-only") || strings.Contains(user, "guide-") || strings.Contains(user, "hand-") {
			t.Error("operator and task text were mixed")
		}
		mu.Lock()
		seen[key] = append(seen[key], system)
		first := len(seen[key]) == 1
		mu.Unlock()
		// Block before writer selection. A different repo completes under
		// the edited settings while this dispatch retains its frozen text.
		if key == (trace{"demo/checkout", "planner", false}) && first {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		status := http.StatusOK
		answer := `{"approved":true,"feedback":"ok"}`
		switch msg.Model {
		case "planner":
			answer = `{"advice":"Read y."}`
		case "writer", "routed", "fix", "judge", "routed-judge":
			status = http.StatusServiceUnavailable
		case "writer-backup", "fix-backup":
			answer = `{"summary":"change","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		case "judge-backup", "peer":
		default:
			return nil, errors.New("unexpected model")
		}
		payload := fmt.Sprintf(`{"usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[{"message":{"content":%q}}]}`, answer)
		if status != http.StatusOK {
			payload = `{"error":{"message":"rejected before generation"}}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}}
	first := e.db.Tasks[2]
	func() {
		ctx, job := callJob(t, e)
		done := make(chan struct{})
		go func() { defer close(done); e.work(t.Context(), ctx, job) }()
		defer func() { close(release); <-done }()
		select {
		case <-entered:
		case <-done:
			t.Fatal("first dispatch terminated before planning")
		case <-time.After(5 * time.Second):
			t.Fatal("planner not called")
		}
		applyPolicy(t, e, `{"prompt_templates":`+templates("new")+`,
		"repo_policies":[{"repo":"demo/cart","code_prompt_template":"shared","review_prompt_template":"shared"},
		{"repo":"demo/checkout","code_prompt_template":"write","review_prompt_template":"check"}]}`)
		if !e.step(t.Context()) || e.db.Tasks[1].Status != "pr_open" {
			t.Fatal("second repository did not finish independently")
		}
	}()
	if first.Status != "pr_open" || !e.step(t.Context()) || e.db.Tasks[0].Status != "pr_open" {
		t.Fatal("missing initial publication")
	}
	f.status = taskSignal(first, "changes_requested", "revision")
	if err := e.SyncPRs(t.Context(), first.ID); err != nil || first.Status != "queued" {
		t.Fatal("missing repair", err)
	}
	first.Next = time.Time{}
	if !e.step(t.Context()) || first.Status != "pr_open" || len(f.publications) != 4 || f.publications[3].ExpectedHead != first.Head || e.db.PRs != 3 {
		t.Fatal("repair did not reuse the original PR")
	}
	verify := func(task, model string, repair bool, prefix, manual, extra string) {
		t.Helper()
		k := trace{task, model, repair}
		got := seen[k]
		want := "\n\nAdditional operator guidance, subordinate to the fixed instructions above:\nguide-team\n\nhand-" + manual
		if extra != "" {
			want += "\n\nguide-" + extra
		}
		want += "\n\nKeep the original role, safety boundaries and exact JSON response contract."
		if len(got) != 1 || !strings.HasPrefix(got[0], prefix) || !strings.HasSuffix(got[0], want) ||
			strings.Contains(strings.TrimSuffix(got[0], want), "guide-") {
			t.Errorf("wrong prompt for %s / %s repair=%v, calls=%d", task, model, repair, len(got))
		}
		delete(seen, k)
	}
	for _, tc := range []struct {
		repo, writer, judge, rev string
		repair                   bool
	}{
		{"demo/checkout", "routed", "routed-judge", "old", false},
		{"demo/cart", "writer", "judge", "", false},    // same ID as the role
		{"demo/neutral", "writer", "judge", "", false}, // no repository policy
		{"demo/checkout", "fix", "routed-judge", "new", true},
	} {
		code, review, manual, backup := "", "", "code", "writer-backup"
		if tc.rev != "" {
			code, review = tc.rev+"-code", tc.rev+"-review"
		}
		if tc.repair {
			manual, backup = "fix", "fix-backup"
		}
		for _, model := range []string{tc.writer, backup} {
			verify(tc.repo, model, tc.repair, "You propose", manual, code)
		}
		for _, model := range []string{tc.judge, "judge-backup"} {
			verify(tc.repo, model, tc.repair, "You are an independent", "review", review)
		}
		verify(tc.repo, "planner", tc.repair, "You are a read-only", "plan", "")
		verify(tc.repo, "peer", tc.repair, "You are an independent", "peer", "")
	}
	if len(seen) != 0 {
		t.Fatal("unexpected model calls", len(seen))
	}
	view, err := e.View()
	if err != nil || strings.Contains(string(view), "guide-") || strings.Contains(string(view), "hand-") {
		t.Fatal("operator guidance leaked into task state", err)
	}
}

type repoStatusFixture struct {
	*recorder
	observations map[string]forge.Status
}

func (f repoStatusFixture) Status(_ context.Context, repo string, _ int) (forge.Status, error) {
	return f.observations[repo], nil
}
func TestRepoPolicyRuntimeFeedback(t *testing.T) {
	for _, tc := range []struct{ flag, state, other string }{
		{"manual_ci", "failed", "manual_review"},
		{"manual_unexplained_ci", "failed", "manual_review"},
		{"manual_review", "changes_requested", "manual_conflict"},
		{"manual_conflict", "conflict", "manual_ci"},
	} {
		for _, global := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/global=%t", tc.flag, global), func(t *testing.T) {
				e, f := runtimePolicyRepos(t)
				for range 3 {
					if !e.step(t.Context()) {
						t.Fatal("missing publication")
					}
				}
				applyPolicy(t, e, fmt.Sprintf(`{"workflow":{"%s":%t},"repo_policies":[
				{"repo":"demo/checkout","%s":true},{"repo":"demo/cart","%s":false,"%s":true}]}`, tc.flag, global, tc.flag, tc.flag, tc.other))
				observations := make(map[string]forge.Status)
				for _, task := range e.db.Tasks {
					status := taskSignal(task, tc.state, "operator feedback")
					status.CIUnexplained = tc.flag == "manual_unexplained_ci"
					observations[task.Repo] = status
				}
				e.forge = repoStatusFixture{f, observations}
				e.poll(t.Context())
				for _, task := range e.db.Tasks {
					if global || task.Repo == "demo/checkout" {
						if task.Status != "failed" || !strings.Contains(task.Error, "operator feedback") || task.Attempt >= task.Max {
							t.Fatal("manual handling not applied", task.Repo, task.Status)
						}
					} else {
						if task.Status != "queued" || !strings.Contains(task.Feedback, "operator feedback") {
							t.Fatal("unrelated trigger disabled repair", task.Repo, task.Status)
						}
						task.Next = time.Time{}
					}
				}
				if global {
					if e.step(t.Context()) || len(f.publications) != 3 {
						t.Fatal("repository relaxed manual handling")
					}
				} else {
					if !e.step(t.Context()) || !e.step(t.Context()) || e.step(t.Context()) || len(f.publications) != 5 || e.db.PRs != 3 {
						t.Fatal("unexpected automatic repairs")
					}
					for _, p := range f.publications[3:] {
						if p.ExpectedHead != "head" || p.ExpectedPR != 9 || p.Repo == "demo/checkout" {
							t.Fatal("wrong PR repaired")
						}
					}
				}
			})
		}
	}
}

func TestRepoPolicyRuntimeApprovalChanges(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		global, before, after bool
	}{
		{"enabled during work", false, false, true},
		{"disabled during work", false, true, false},
		{"global cannot be relaxed", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			set := func(global, repo bool) {
				applyPolicy(t, e, fmt.Sprintf(`{"require_approval":%t,"repo_policies":[{"repo":"demo/checkout","require_approval":%t}]}`, global, repo))
			}
			set(tc.global, tc.before)
			ctx, job := callJob(t, e)
			set(tc.global, tc.after)
			e.work(t.Context(), ctx, job)
			task := e.find(job.ID)
			if task.Status != "awaiting_approval" || task.ApprovalID == "" || len(f.publications) != 0 || e.db.PRs != 0 || len(task.Calls) != 2 {
				t.Fatal("approval bypassed", task.Status)
			}
			approval, cost := task.ApprovalID, task.Cost
			set(false, false)
			if e.step(t.Context()) || task.Status != "awaiting_approval" || e.Decide(job.ID, approval, "approve", "") != nil {
				t.Fatal("changed settings invalidated or bypassed approval")
			}
			if !e.step(t.Context()) || task.Status != "pr_open" || len(f.requested) != 1 || len(task.Calls) != 2 || task.Cost != cost || len(f.publications) != 1 {
				t.Fatal("approval replay ran the model")
			}
		})
	}
}

type policyTwoFiles struct{ *recorder }

func (m policyTwoFiles) Snapshot(ctx context.Context, repo, base string) (forge.Snapshot, error) {
	s, err := m.recorder.Snapshot(ctx, repo, base)
	s.Files["src/z"] = "original"
	return s, err
}

func (m policyTwoFiles) Propose(ctx context.Context, req agent.Task) (agent.Proposal, error) {
	p, err := m.recorder.Propose(ctx, req)
	p.Changes["src/z"] = "additional"
	return p, err
}

func TestRepoPolicyRuntimePatchLimits(t *testing.T) {
	// The fixture replaces one line in each of two files: four
	// changed lines. Exact bounds pass; first-pass violations skip testing.
	for _, tc := range []struct {
		name                               string
		files, lines, repoFiles, repoLines int
		pass                               bool
	}{
		{"inherited", 2, 4, 0, 0, true}, {"exact", 4, 30, 2, 4, true},
		{"file", 4, 30, 1, 4, false}, {"line", 4, 30, 2, 3, false},
		{"stricter global file", 1, 30, 50, 5000, false}, {"stricter global line", 4, 3, 50, 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
			applyPolicy(t, e, fmt.Sprintf(`{"max_files":%d,"max_lines":%d,"repo_policies":[{"repo":"demo/checkout","max_files":%d,"max_lines":%d}]}`, tc.files, tc.lines, tc.repoFiles, tc.repoLines))
			checked := false
			e.test = func(context.Context, string, []string, map[string]string) (string, error) {
				checked = true
				return "", nil
			}
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || checked != tc.pass || (job.Status == "pr_open") != tc.pass || (len(f.publications) == 1) != tc.pass || len(f.requested) != 1 {
				t.Fatal("wrong patch boundary", job.Status, job.Error)
			}
			if !tc.pass && (len(job.Calls) != 1 || job.ApprovalID != "" || len(e.db.Pending) != 0 || e.db.PRs != 0) {
				t.Fatal("blocked patch reached reviewer or publication")
			}
		})
	}
}

func TestRepoPolicyRuntimePatchChangesDuringWork(t *testing.T) {
	for _, field := range []string{"max_files", "max_lines"} {
		for _, tighten := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/tighten=%t", field, tighten), func(t *testing.T) {
				e, f := liveHarness(t)
				e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
				set := func(strict bool) {
					limit := 10
					if strict {
						limit = 1
					}
					applyPolicy(t, e, fmt.Sprintf(`{"repo_policies":[{"repo":"demo/checkout","%s":%d}]}`, field, limit))
				}
				set(!tighten)
				ctx, job := callJob(t, e)
				if !tighten {
					set(false)
				}
				checked := false
				e.test = func(context.Context, string, []string, map[string]string) (string, error) {
					checked = true
					if tighten {
						set(true)
					}
					return "", nil
				}
				e.work(t.Context(), ctx, job)
				task := e.find(job.ID)
				if checked != tighten || len(f.publications) != 0 || e.db.PRs != 0 || task.ApprovalID != "" || len(e.db.Pending) != 0 || task.Status == "pr_open" || len(f.requested) != 1 {
					t.Fatal("policy change authorized an oversized patch", task.Status)
				}
			})
		}
	}
}

func TestRepoPolicyRuntimeTestTimeout(t *testing.T) {
	for _, tc := range []struct{ global, repo, want int }{
		{33, 0, 33}, {16, 90, 16}, {0, 42, 42}, {24, 1, 1},
	} {
		t.Run(fmt.Sprintf("%d/%d", tc.global, tc.repo), func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, fmt.Sprintf(`{"workflow":{"test_timeout_seconds":%d},"repo_policies":[{"repo":"demo/checkout","test_timeout_seconds":%d}]}`, tc.global, tc.repo))
			ctx, job := callJob(t, e)
			// Changing the timeout after claim cannot change the sandbox's
			// frozen deadline. The one-second case also waits for expiry.
			applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","test_timeout_seconds":7}]}`)
			start := time.Now()
			var deadline, observed time.Time
			expired := false
			e.test = func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
				deadline, _ = ctx.Deadline()
				observed = time.Now()
				if tc.want == 1 {
					select {
					case <-ctx.Done():
						expired = errors.Is(ctx.Err(), context.DeadlineExceeded)
						return "", nil // A late success cannot authorize a review.
					case <-time.After(3 * time.Second):
						return "", errors.New("sandbox did not time out")
					}
				}
				return "", nil
			}
			e.work(t.Context(), ctx, job)
			d := time.Duration(tc.want) * time.Second
			if deadline.Before(start.Add(d)) || deadline.After(observed.Add(d)) {
				t.Fatalf("wrong sandbox timeout %s", deadline.Sub(observed))
			}
			if tc.want == 1 {
				if len(f.publications) != 0 || len(e.find(job.ID).Calls) != 1 || !expired {
					t.Fatal("expired test authorized review or publication")
				}
			} else if len(f.publications) != 1 {
				t.Fatal("ordinary check did not publish")
			}
		})
	}
}

func TestRepoPolicyRuntimeApprovalJournal(t *testing.T) {
	e, f := liveHarness(t)
	e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
	const allow = `{"repo_policies":[{"repo":"demo/checkout","require_approval":true,"max_files":2,"max_lines":4}]}`
	const files = `{"repo_policies":[{"repo":"demo/checkout","require_approval":true,"max_files":1}]}`
	const lines = `{"repo_policies":[{"repo":"demo/checkout","require_approval":true,"max_lines":3}]}`
	applyPolicy(t, e, allow)
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "awaiting_approval" {
		t.Fatal("missing review")
	}
	approval, journal, cost := task.ApprovalID, task.JournalDigest, task.Cost
	before := e.db.Pending[task.ID]
	for _, limit := range []string{files, lines} {
		applyPolicy(t, e, limit)
		if e.Decide(task.ID, approval, "approve", "") == nil || task.Status != "awaiting_approval" || task.ApprovalID != approval || task.JournalDigest != journal || len(f.publications) != 0 {
			t.Fatal("approved a patch beyond current limits")
		}
	}
	applyPolicy(t, e, allow)
	if e.Decide(task.ID, approval, "approve", "") != nil {
		t.Fatal("valid approval rejected")
	}
	f.loseResponse = true
	if !e.step(t.Context()) || task.Status != "queued" || len(f.publications) != 1 || !reflect.DeepEqual(f.publications[0], before) || len(f.requested) != 1 || task.Cost != cost {
		t.Fatal("wrong initial journal submission")
	}
	applyPolicy(t, e, files)
	x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
	restored := x.find(task.ID)
	restored.Next = time.Time{}
	if !x.step(t.Context()) || len(xf.publications) != 0 || len(xf.requested) != 0 || restored.Status != "failed" || restored.JournalDigest != journal || !reflect.DeepEqual(x.db.Pending[task.ID], before) {
		t.Fatal("restart failed to enforce current patch limits or lost private journal", restored.Status)
	}
	applyPolicy(t, x, allow)
	if x.Action(task.ID, "retry") != nil {
		t.Fatal("journal not retryable")
	}
	ctx, replay := callJob(t, x)
	applyPolicy(t, x, lines)
	x.work(t.Context(), ctx, replay)
	if len(xf.publications) != 0 || len(xf.requested) != 0 || restored.JournalDigest != journal || restored.Status != "failed" {
		t.Fatal("policy tightened after journal claim was bypassed", restored.Status)
	}
	applyPolicy(t, x, allow)
	if x.Action(task.ID, "retry") != nil || !x.step(t.Context()) || restored.Status != "pr_open" || len(xf.publications) != 1 || !reflect.DeepEqual(xf.publications[0], before) || restored.Cost != cost || x.db.Spent != cost || x.db.PRs != 1 || len(xf.requested) != 0 || len(restored.Calls) != 2 || len(x.db.Pending) != 0 {
		t.Fatal("approved replay mutated payload, incurred extra cost or lost its reservation")
	}
}

func TestRepoPolicyRuntimePerRepoIsolation(t *testing.T) {
	e, f := runtimePolicyRepos(t)
	e.forge, e.models = policyTwoFiles{f}, policyTwoFiles{f}
	applyPolicy(t, e, `{"max_files":2,"max_lines":4,"workflow":{"test_timeout_seconds":59},
	"repo_policies":[
		{"repo":"demo/checkout","max_lines":3,"test_timeout_seconds":1},
		{"repo":"demo/cart","require_approval":true,"test_timeout_seconds":13}
	]}`)
	strict, approval, normal := e.db.Tasks[2], e.db.Tasks[1], e.db.Tasks[0]
	checks := 0
	e.test = func(ctx context.Context, _ string, _ []string, _ map[string]string) (string, error) {
		checks++
		deadline, ok := ctx.Deadline()
		want := 59 * time.Second
		if checks == 1 || checks == 3 {
			want = 13 * time.Second
		}
		if d := time.Until(deadline); !ok || d > want || d < want-2*time.Second {
			t.Fatalf("sandbox %d timeout=%s want=%s", checks, d, want)
		}
		return "", nil
	}
	if !e.step(t.Context()) || len(strict.Calls) != 1 || checks != 0 || len(f.publications) != 0 {
		t.Fatal("first repository did not enforce the line cap")
	}
	if strict.Status == "queued" && e.Action(strict.ID, "pause") != nil {
		t.Fatal("could not pause first repository")
	}
	if !e.step(t.Context()) || checks != 1 || approval.Status != "awaiting_approval" || approval.ApprovalID == "" || len(f.publications) != 0 {
		t.Fatal("second repository skipped approval")
	}
	if !e.step(t.Context()) || checks != 2 || normal.Status != "pr_open" || len(f.publications) != 1 || f.publications[0].Repo != normal.Repo {
		t.Fatal("unconfigured repository inherited another repository's policy")
	}
	if e.Decide(approval.ID, approval.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || len(f.publications) != 2 || len(f.requested) != 3 || f.publications[1].Repo != approval.Repo || checks != 2 {
		t.Fatal("wrong approved publication")
	}
	f.status = taskSignal(approval, "changes_requested", "again")
	if e.SyncPRs(t.Context(), approval.ID) != nil || approval.Status != "queued" {
		t.Fatal("missing correction")
	}
	approval.Next = time.Time{}
	if !e.step(t.Context()) || approval.Status != "awaiting_approval" || len(f.publications) != 2 {
		t.Fatal("repair bypassed repository approval")
	}
	if e.Decide(approval.ID, approval.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || len(f.publications) != 3 || f.publications[2].ExpectedPR != approval.Number || len(f.requested) != 4 || e.db.PRs != 2 {
		t.Fatal("repair did not update the approved PR")
	}
}
