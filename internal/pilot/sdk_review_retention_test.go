package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Keep the real SDK transport, metering and state machine. Only the HTTP
// exchange, repository and sandbox are local test doubles.
type sdkReviewFixture struct {
	repo   *reviewRepo
	tests  int
	mu     sync.Mutex
	calls  []string
	reject string
	code   int
	body   string
	refuse string
}

func (f *sdkReviewFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var job struct{ Model string }
	if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" || json.NewDecoder(r.Body).Decode(&job) != nil {
		return nil, fmt.Errorf("unexpected SDK request")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, job.Model)
	if job.Model == f.reject {
		return catalogResponse(f.code, f.body), nil
	}
	output := `{"approved":true,"feedback":"ok"}`
	if job.Model == "writer" {
		output = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
	} else if job.Model == f.refuse {
		output = `{"approved":false,"feedback":"Keep the old API"}`
	}
	return catalogResponse(200, fmt.Sprintf(`{"status":"completed","usage":{"input_tokens":20,"output_tokens":8},"output":%q}`, output)), nil
}

func sdkReviewHarness(t *testing.T, parallel bool) (*sdkReviewFixture, func() *Engine) {
	t.Helper()
	old, base := liveHarness(t)
	cfg := sdkGatewayConfig(old.defaults)
	cfg.Data, cfg.Approval, cfg.Retries = t.TempDir(), false, 2
	cfg.Providers, cfg.Team.Main.Fallback = nil, nil
	for _, phase := range []string{"first", "repair"} {
		name := "qa-" + phase
		cfg.Team.Specialists = append(cfg.Team.Specialists, Specialist{
			Name: name, Stage: "review", When: phase, Parallel: parallel,
			OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{Model: name}},
		})
	}
	f := &sdkReviewFixture{repo: &reviewRepo{base, reviewBase, "old"}, code: 400, body: `{"status":"rejected"}`}
	client := &agent.Client{APIKey: "synthetic-fixture", HTTPClient: &http.Client{Transport: f}}
	check := func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
		f.tests++
		return old.test(ctx, image, cmd, files)
	}
	return f, func() *Engine {
		t.Helper()
		e, err := Open(cfg, f.repo, client, check)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		if len(e.db.Tasks) == 0 {
			if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		return e
	}
}

func checkSDKReviewClassification(t *testing.T, e *Engine, task *Task) {
	t.Helper()
	history := e.db.History[task.ID]
	if len(history) == 0 || history[len(history)-1].Attempt != task.Attempt {
		t.Fatal("missing rejected review attempt")
	}
	group, recorded := failureGroup(task), history[len(history)-1].Failure
	if group != "模型调用" || recorded != group {
		t.Fatal("gateway rejection misclassified", group, recorded, task.Error)
	}
}

func TestAgentSDKRejectedReviewRetainsTestedPatch(t *testing.T) {
	for _, phase := range []string{"first", "repair"} {
		for _, status := range []int{400, 401, 403, 413, 422} {
			t.Run(fmt.Sprintf("%s/%d", phase, status), func(t *testing.T) {
				f, open := sdkReviewHarness(t, false)
				e := open()
				task := e.db.Tasks[0]
				if phase == "repair" {
					f.refuse = "qa-first"
					if !e.step(t.Context()) || task.Status != "queued" || !strings.Contains(task.Feedback, "Keep the old API") {
						t.Fatal("expected real patch feedback", task.Status, task.Error)
					}
					task.Next, f.refuse = time.Time{}, ""
				}
				before, feedback, attempt := task.Cost, task.Feedback, task.Attempt+1
				firstCall := len(f.calls)
				qa := "qa-" + phase
				f.reject, f.code = qa, status
				if !e.step(t.Context()) || task.Status != "failed" || task.Attempt != attempt || task.Max <= attempt ||
					task.Feedback != feedback || task.ReviewStop != reviewService || f.tests != attempt ||
					!slices.Equal(f.calls[firstCall:], []string{"writer", "reviewer", qa}) || len(f.repo.publications) != 0 ||
					len(e.db.Pending) != 0 || len(e.db.Inflight) != 0 || e.step(t.Context()) {
					t.Fatal("review did not stop cleanly", task.Status, task.Error, f.calls)
				}
				checkCallSpend(t, before+.000092, task.Cost, e.db.Spent)
				checkCallSpend(t, 0, e.reserved)
				c := e.db.ReviewCandidates[task.ID]
				if !c.matches(task) || c.AuthorizedRevision != "" || c.Changes["src/y"] != "new" {
					t.Fatal("lost tested patch or granted a retry before consent", task.Error)
				}
				stale := reviewQuote(t, e)
				callSnapshot(t, e)
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				f.reject = ""
				e = open()
				task = e.find(task.ID)
				checkSDKReviewClassification(t, e, task)
				if task.Feedback != feedback || e.step(t.Context()) || e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{stale.Revision, true}) == nil {
					t.Fatal("restart lost phase or dispatched with stale consent")
				}
				enqueueReview(t, e)
				if !e.step(t.Context()) || task.Status != "awaiting_approval" || task.ApprovalID == "" ||
					len(e.db.ReviewCandidates) != 0 || f.tests != attempt+1 || len(f.repo.publications) != 0 ||
					e.db.Pending[task.ID].Changes["src/y"] != "new" || !slices.Equal(f.calls[firstCall:], []string{"writer", "reviewer", qa, "reviewer", qa}) {
					t.Fatal("expected one writer and two full review rounds before manual approval", task.Status, task.Error, f.calls)
				}
				checkCallSpend(t, before+.000148, task.Cost, e.db.Spent)
				checkCallSpend(t, 0, e.reserved)
				callSnapshot(t, e)
			})
		}
	}
}

func TestAgentSDKRejectedReviewNeedsFreshConsent(t *testing.T) {
	f, open := sdkReviewHarness(t, false)
	e := open()
	task := e.db.Tasks[0]
	f.reject, f.code = "reviewer", 401
	if !e.step(t.Context()) || task.Status != "failed" {
		t.Fatal("expected initial review stop", task.Status, task.Error)
	}
	stale := reviewQuote(t, e)
	enqueueReview(t, e)
	if !e.step(t.Context()) || task.Status != "failed" || task.Attempt != 2 || task.Feedback != "" ||
		f.tests != 2 || !slices.Equal(f.calls, []string{"writer", "reviewer", "reviewer"}) {
		t.Fatal("second rejection lost the review phase", task.Status, task.Error, f.calls)
	}
	checkSDKReviewClassification(t, e, task)
	checkCallSpend(t, .000064, task.Cost, e.db.Spent)
	checkCallSpend(t, 0, e.reserved)
	callSnapshot(t, e)
	f.reject = ""
	q := reviewQuote(t, e)
	if q.SourceAttempt != 2 || q.Queued || q.Revision == stale.Revision || q.EstimateUSD != stale.EstimateUSD ||
		e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{stale.Revision, true}) == nil || e.step(t.Context()) {
		t.Fatal("reused the previous consent", q)
	}
	if err := e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{q.Revision, true}); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || task.Attempt != 3 || task.ApprovalID == "" ||
		f.tests != 3 || !slices.Equal(f.calls, []string{"writer", "reviewer", "reviewer", "reviewer", "qa-first"}) ||
		len(f.repo.publications) != 0 || e.db.Pending[task.ID].Changes["src/y"] != "new" {
		t.Fatal("renewed review skipped a check or repeated coding", task.Status, task.Error, f.calls)
	}
	checkCallSpend(t, .000120, task.Cost, e.db.Spent)
	checkCallSpend(t, 0, e.reserved)
	callSnapshot(t, e)
}

func TestAgentSDKRejectedReviewRetentionLimits(t *testing.T) {
	for _, mode := range []string{"billed", "uncertain", "mixed-refusal", "existing-pr", "transient"} {
		t.Run(mode, func(t *testing.T) {
			f, open := sdkReviewHarness(t, mode == "mixed-refusal")
			e := open()
			task := e.db.Tasks[0]
			want, published := "failed", 0
			f.reject = "qa-first"
			switch mode {
			case "billed":
				f.body = `{"status":"failed","usage":{"input_tokens":7,"output_tokens":0}}`
			case "uncertain":
				f.body = `{"status":"rejected","usage":null}`
			case "mixed-refusal":
				f.refuse = "reviewer"
			case "existing-pr":
				f.reject, published = "qa-repair", 1
				if !e.step(t.Context()) || task.Status != "pr_open" {
					t.Fatal(task.Status, task.Error)
				}
				f.repo.status = taskSignal(task, "failed", "repair failing CI")
				f.repo.status.BaseSHA = reviewBase
				if err := e.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "queued" {
					t.Fatal(task.Status, err)
				}
				task.Next = time.Time{}
			case "transient":
				f.code, want = 429, "queued"
			}
			if !e.step(t.Context()) || task.Status != want || f.tests != published+1 ||
				len(f.repo.publications) != published || !slices.Contains(f.calls, f.reject) || len(e.db.ReviewCandidates) != 0 ||
				len(e.db.Pending) != 0 || len(e.db.Inflight) != 0 || e.reviewQuoteLocked(AdminEntry(), task) != nil {
				t.Fatal("unexpected candidate, dispatch or billing state", task.Status, task.Error, f.calls)
			}
			if mode == "mixed-refusal" && !strings.Contains(task.Feedback, "Keep the old API") {
				t.Fatal("lost parallel refusal", task.Feedback)
			}
			if mode == "billed" {
				checkCallSpend(t, .000099, task.Cost, e.db.Spent)
			}
			if mode == "uncertain" && !task.Calls[len(task.Calls)-1].Estimated {
				t.Fatal("ambiguous response was not estimated")
			}
			checkCallSpend(t, 0, e.reserved)
			callSnapshot(t, e)
		})
	}
}
