package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

const reviewBase = "aabbccddee11223344556677889900aabbccddee"
const reviewPolicy = `{"workflow":{"pause_review_failure":true},"agents":{
	"planner":{"enabled":true,"model":"plan"},"main":{"model":"code"},
	"reviewer":{"model":"review","fallback":{"model":"fallback"}},
	"specialists":[{"enabled":true,"stage":"review","name":"QA","model":"QA","when":"first","parallel":true,"depends_on":["审查"]},
	{"enabled":true,"stage":"review","name":"repair","model":"second","when":"repair"}]}}`

type reviewRepo struct {
	*recorder
	sha      string
	original string
}

func (f *reviewRepo) Snapshot(ctx context.Context, repo, base string) (forge.Snapshot, error) {
	snap, err := f.recorder.Snapshot(ctx, repo, base)
	snap.SHA = f.sha
	snap.Files["src/y"] = f.original
	return snap, err
}

type reviewModels struct {
	mu          sync.Mutex
	calls       []string
	unavailable bool
	bad         string
	tests       int
	testErr     error
	compromised bool
}

func (m *reviewModels) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var req struct{ Model string }
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, req.Model)
	code, content := 200, `{"approved":true,"feedback":"passed"}`
	if !m.unavailable && (bytes.Contains(raw, []byte("do a fresh review")) || bytes.Contains(raw, []byte("regenerate full solution"))) {
		m.compromised = true
	}
	switch req.Model {
	case "plan":
		content = `{"advice":"do a fresh review"}`
	case "code":
		content = `{"summary":"change y","edits":[{"path":"src/y","before":"old","after":"new"}]}`
	case "review", "fallback", "routed":
		if m.unavailable {
			code = 503
		}
	case "QA", "second":
		switch m.bad {
		case "refusal":
			content = `{"approved":false,"feedback":"logic bug"}`
		case "unauthorized":
			code = 401
		case "format":
			content = `{}`
		case "rate":
			code = 429
		}
	default:
		return nil, errors.New("unexpected model")
	}
	body := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, content)
	if code != http.StatusOK {
		body = `{"error":{"message":"rejected before generation"}}`
	}
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func startReview(t *testing.T, cfg string) (*Engine, *reviewRepo, *reviewModels) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, cfg)
	repo := &reviewRepo{f, reviewBase, "old"}
	m := &reviewModels{unavailable: true}
	e.models = &agent.Client{APIKey: "review-test-secret", HTTPClient: &http.Client{Transport: m}}
	e.forge = repo
	check := e.test
	e.test = func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
		m.tests++
		if m.testErr != nil {
			return "", m.testErr
		}
		return check(ctx, image, cmd, files)
	}
	return e, repo, m
}

func failedReview(t *testing.T) (*Engine, *reviewRepo, *reviewModels) {
	t.Helper()
	e, repo, m := startReview(t, reviewPolicy)
	if !e.step(t.Context()) {
		t.Fatal("dispatch")
	}
	task := e.db.Tasks[0]
	if task.Status != "failed" || len(e.db.ReviewCandidates) != 1 || len(e.db.Pending) != 0 || task.Attempt != 1 || task.Max <= 1 || len(repo.publications) > 0 || m.tests != 1 || !slices.Equal(m.calls, []string{"plan", "code", "review", "fallback"}) {
		t.Fatalf("candidate missing, status %s err %s calls %v", task.Status, task.Error, m.calls)
	}
	callSnapshot(t, e)
	return e, repo, m
}

func reviewQuote(t *testing.T, e *Engine) *ReviewRetryQuote {
	t.Helper()
	out, err := e.TaskDetail(AdminEntry(), e.db.Tasks[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Quote *ReviewRetryQuote `json:"review_retry"`
	}
	if json.Unmarshal(out.Body, &reply) != nil || reply.Quote == nil || reply.Quote.EstimateUSD <= 0 || reply.Quote.BaseSHA != reviewBase ||
		bytes.Contains(out.Body, []byte("review_candidates")) || bytes.Contains(out.Body, []byte("authorized_revision")) {
		t.Fatal(string(out.Body))
	}
	return reply.Quote
}

func enqueueReview(t *testing.T, e *Engine) {
	t.Helper()
	q := reviewQuote(t, e)
	if err := e.RetryReview(AdminEntry(), e.db.Tasks[0].ID, ReviewRetryInput{q.Revision, true}); err != nil {
		t.Fatal(err)
	}
	if scheduled := reviewQuote(t, e); !scheduled.Queued || scheduled.Revision != "" || scheduled.EstimateUSD != q.EstimateUSD {
		t.Fatal(scheduled)
	}
	callSnapshot(t, e)
}

func TestReviewRetryRestartsAndRechecksAllReviewers(t *testing.T) {
	ctx := t.Context()
	e, repo, m := failedReview(t)
	id := e.db.Tasks[0].ID
	for _, mode := range []string{"full", "summary", "report"} {
		view, err := e.StateView(AdminEntry(), mode, "")
		if err != nil || bytes.Contains(view.Body, []byte("review_candidates")) || bytes.Contains(view.Body, []byte("review_retry")) || bytes.Contains(view.Body, []byte(e.db.ReviewCandidates[id].Digest)) {
			t.Fatal(mode, err)
		}
	}
	stale := reviewQuote(t, e)
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.step(ctx) || x.RetryReview(AdminEntry(), id, ReviewRetryInput{stale.Revision, true}) == nil {
		t.Fatal("stale confirmation")
	}
	q := reviewQuote(t, x)
	cost := 0.0
	for _, r := range x.cfg.attemptRoles(x.db.Tasks[0].Repo, x.db.Tasks[0].Source, false) {
		if r.stage == "review" {
			cost += r.estimate()
		}
	}
	if cost != q.EstimateUSD || cost >= x.cfg.reservation() || q.Queued || q.SourceAttempt != 1 {
		t.Fatal(q, cost)
	}
	enqueueReview(t, x)
	for _, action := range []string{"pause", "resume", "prioritize"} {
		if err := x.Action(id, action); err != nil || x.db.Tasks[0].ReviewSource != 1 {
			t.Fatal(action, err)
		}
		callSnapshot(t, x)
	}
	y, _ := bootCallSnapshot(t, x, callSnapshot(t, x))
	y.models, y.forge = e.models, repo
	m.unavailable = false
	sub, job, ok := y.claim(ctx)
	if !ok || y.reserved != cost || len(y.allowance.claims[id]) != 2 || job.reviewDraft == nil || len(y.db.ReviewCandidates) != 0 || y.db.Tasks[0].ReviewSource != 0 {
		t.Fatal("bad claim", ok, y.reserved, cost)
	}
	for _, mode := range []string{"summary", "full"} {
		view, err := y.StateView(AdminEntry(), mode, "")
		if err != nil || !bytes.Contains(view.Body, []byte(`"review_source_attempt":1`)) || bytes.Contains(view.Body, []byte("review_candidates")) {
			t.Fatal("running provenance", mode, err)
		}
	}
	restarted, _ := bootCallSnapshot(t, y, callSnapshot(t, y))
	if restarted.db.Tasks[0].Status != "failed" || restarted.step(ctx) || len(restarted.db.ReviewCandidates) != 0 {
		t.Fatal("interrupted re-review regenerated code")
	}
	y.work(ctx, sub, job)
	task := y.db.Tasks[0]
	if task.Status != "awaiting_approval" || task.ApprovalID == "" || len(y.db.Pending) != 1 || len(repo.publications) != 0 || m.tests != 2 || m.compromised ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "fallback", "review", "QA"}) {
		t.Fatalf("%+v tests %d calls %v", task, m.tests, m.calls)
	}
	if y.db.Pending[id].Changes["src/y"] != "new" || y.db.Pending[id].BaseSHA != reviewBase || y.cfg.Approval {
		t.Fatal("patch/approval")
	}
	checkCallSpend(t, .0004, y.db.Spent, task.Cost)
	checkCallSpend(t, 0, y.reserved)
	history, _ := y.AttemptHistory(id)
	if len(history) != 2 || history[0].ReviewSource != 1 || history[0].Calls != 2 || history[0].Review == "" || history[1].ReviewSource != 0 {
		t.Fatal(history)
	}
	callSnapshot(t, y)
	if y.Decide(id, q.Revision, "approve", "") == nil || y.Decide(id, task.ApprovalID, "approve", "") != nil || !y.step(ctx) ||
		len(repo.publications) != 1 || task.Status != "pr_open" || m.tests != 2 || len(m.calls) != 6 {
		t.Fatal("manual approval", task.Status, task.Error)
	}
	callSnapshot(t, y)
}

func TestReviewRetryStopsBeforeUnapprovedWork(t *testing.T) {
	for _, mode := range []string{"base", "diff", "test", "unavailable", "refusal", "abort", "cancel", "changed-policy", "restore", "budget", "repair-route", "cap"} {
		t.Run(mode, func(t *testing.T) {
			e, repo, m := failedReview(t)
			task := e.db.Tasks[0]
			ctx := t.Context()
			if mode == "cap" {
				limit := reviewQuote(t, e).EstimateUSD
				applyPolicy(t, e, fmt.Sprintf(`{"model_routes":[{"source":"issue","max_attempt_usd":%g,"reviewer":{"model":"routed"}}]}`, limit))
				if !e.cfg.routeEstimates().forTask(task, false).Blocked || reviewQuote(t, e).EstimateUSD != limit {
					t.Fatal("wrong cap for re-review")
				}
			}
			if mode == "repair-route" {
				// A regular retry after a failed test is a repair. A re-review
				// must keep that condition even though it skips the writer.
				if err := e.Action(task.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				task.Feedback = "test reported a problem"
				if !e.step(ctx) || task.Status != "failed" {
					t.Fatal(task.Status)
				}
			}
			enqueueReview(t, e)
			q := reviewQuote(t, e)
			m.unavailable = false
			m.calls = nil
			m.tests = 0
			switch mode {
			case "base":
				repo.sha = strings.Repeat("b", 40)
			case "diff":
				repo.original = "other"
			case "test":
				m.testErr = agent.ErrTestFailed
			case "unavailable":
				m.unavailable = true
			case "refusal":
				m.bad = "refusal"
			case "budget":
				e.db.Spent = e.cfg.Budget
				if e.step(ctx) || len(m.calls) != 0 || task.ReviewSource == 0 {
					t.Fatal("spent budget dispatched")
				}
				return
			case "restore":
				e.db.Paused = true
				e.db.RestoreReview = restoreMarker()
				if err := e.save(); err != nil {
					t.Fatal(err)
				}
				x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
				if x.db.Tasks[0].Status != "failed" || x.db.Tasks[0].ReviewSource != 0 || x.db.ReviewCandidates[task.ID].AuthorizedRevision != "" || x.reviewQuoteLocked(AdminEntry(), x.db.Tasks[0]) != nil {
					t.Fatal("restored paid authorization")
				}
				if x.ConfirmRestore(checkedReview(x.RestoreStatus().ID)) != nil || reviewQuote(t, x).Queued || !x.db.Paused {
					t.Fatal("lost fresh confirmation gate")
				}
				return
			case "changed-policy":
				applyPolicy(t, e, `{"workers":4}`)
				if task.Status != "failed" || task.ReviewSource != 0 || reviewQuote(t, e).Queued || e.step(ctx) {
					t.Fatal("used expired authorization")
				}
				callSnapshot(t, e)
				return
			}
			if mode == "abort" || mode == "cancel" {
				parent, stop := context.WithCancel(ctx)
				defer stop()
				sub, job, ok := e.claim(parent)
				if !ok {
					t.Fatal("claim")
				}
				if mode == "abort" {
					stop()
				} else if err := e.Action(task.ID, "cancel"); err != nil {
					t.Fatal(err)
				}
				e.work(parent, sub, job)
			} else if !e.step(ctx) {
				t.Fatal("not scheduled")
			}
			callSnapshot(t, e)
			if len(repo.publications) != 0 || task.Attempt != q.SourceAttempt+1 || e.step(ctx) {
				t.Fatal("unexpected work", task.Status, task.Attempt)
			}
			want := "failed"
			var calls []string
			tests, held := 0, 0
			switch mode {
			case "test":
				tests = 1
			case "unavailable":
				calls = []string{"review", "fallback"}
				tests, held = 1, 1
			case "refusal":
				calls = []string{"review", "QA"}
				tests = 1
			case "cancel":
				want = "cancelled"
			case "repair-route":
				calls = []string{"review", "second"}
				want = "awaiting_approval"
				tests = 1
			case "cap":
				calls = []string{"routed", "QA"}
				want = "awaiting_approval"
				tests = 1
			}
			if task.Status != want || !slices.Equal(calls, m.calls) || m.tests != tests || len(e.db.ReviewCandidates) != held ||
				(len(e.db.Pending) != 0) != (want == "awaiting_approval") {
				t.Fatalf("status=%s err=%v calls=%v tests=%d held=%d", task.Status, task.Error, m.calls, m.tests, len(e.db.ReviewCandidates))
			}
			if held != 0 && reviewQuote(t, e).SourceAttempt != task.Attempt {
				t.Fatal("stale attempt")
			}
		})
	}
}

func TestReviewCandidateRequiresOnlyTemporaryFailures(t *testing.T) {
	for _, mode := range []string{"default", "last", "empty-sha", "refusal", "format", "unauthorized", "rate", "ok", "sensitive"} {
		t.Run(mode, func(t *testing.T) {
			cfg := strings.Replace(reviewPolicy, `"parallel":true,"depends_on":["审查"]`, `"parallel":true`, 1)
			if mode == "default" || mode == "last" {
				cfg = strings.Replace(cfg, `"pause_review_failure":true`, `"pause_review_failure":false`, 1)
			}
			e, repo, m := startReview(t, cfg)
			task := e.db.Tasks[0]
			m.bad = mode
			if mode == "last" {
				task.Max = 1
			}
			if mode == "empty-sha" {
				repo.sha = strings.Repeat("0", 40)
			}
			if mode == "sensitive" {
				task.Description = "password: sample-only"
				repo.issueBody = task.Description
			}
			if !e.step(t.Context()) {
				t.Fatal("no run")
			}
			held := mode == "last" || mode == "ok" || mode == "rate"
			if held != (len(e.db.ReviewCandidates) > 0) || (held || mode == "empty-sha" || mode == "sensitive" || mode == "format") != (task.Status == "failed") || len(e.db.Pending) != 0 || len(repo.publications) != 0 || m.tests != 1 {
				t.Fatal(task.Status, task.Error, len(e.db.ReviewCandidates))
			}
			if mode == "format" && (task.ReviewStop != reviewService || task.Feedback != "" || e.step(t.Context())) {
				t.Fatal("invalid parallel verdict changed the review phase")
			}
			callSnapshot(t, e)
		})
	}
	if temporaryReviewFailure(errors.Join(&temporaryReviewerError{context.DeadlineExceeded}, errors.New("refusal"))) ||
		temporaryReviewFailure(context.DeadlineExceeded) {
		t.Fatal("non-model failure accepted")
	}
}

func TestReviewRetryAtomicControl(t *testing.T) {
	for _, mode := range []string{"duplicate", "archive", "cancel", "retry", "save", "settings-failure", "batch-failure", "config", "scope"} {
		t.Run(mode, func(t *testing.T) {
			e, _, _ := failedReview(t)
			task := e.db.Tasks[0]
			id := task.ID
			q := reviewQuote(t, e)
			confirm := func() error { return e.RetryReview(AdminEntry(), id, ReviewRetryInput{q.Revision, true}) }
			if e.RetryReview(AdminEntry(), id, ReviewRetryInput{q.Revision, false}) == nil {
				t.Fatal("missing consent")
			}
			switch mode {
			case "config":
				applyPolicy(t, e, `{"workers":3}`)
				if confirm() == nil || reviewQuote(t, e).Revision == q.Revision {
					t.Fatal("stale config")
				}
				return
			case "scope":
				e.cfg.Repos[0].ExcludePaths = []string{"src/y"}
				if confirm() == nil || e.reviewQuoteLocked(AdminEntry(), task) != nil {
					t.Fatal("scope")
				}
				return
			case "duplicate":
				results := make(chan error, 8)
				for range 8 {
					go func() { results <- confirm() }()
				}
				success := 0
				for range 8 {
					if <-results == nil {
						success++
					}
				}
				if success != 1 || len(e.db.Access.Audit) != 1 || e.db.Access.Audit[0].Action != "tasks.review-retry" {
					t.Fatal(success)
				}
				callSnapshot(t, e)
				return
			case "save":
				e.path = t.TempDir() + "/absent/live.json"
				if confirm() == nil || e.fault == nil || task.Status != "failed" || task.ReviewSource != 0 || e.db.ReviewCandidates[id].AuthorizedRevision != "" || e.db.Access != nil && len(e.db.Access.Audit) > 0 {
					t.Fatal("partial confirmation")
				}
				return
			case "settings-failure", "batch-failure":
				enqueueReview(t, e)
				e.path = t.TempDir() + "/absent/live.json"
				var err error
				if mode == "settings-failure" {
					err = e.UpdateSettings(policyPatch(t, e, `{"workers":3}`))
				} else {
					err = e.Action(id, "cancel")
				}
				if err == nil || e.fault == nil || task.Status != "queued" || task.ReviewSource != 1 || e.db.ReviewCandidates[id].AuthorizedRevision != e.revision() {
					t.Fatal("partial rollback", err)
				}
				return
			case "cancel":
				enqueueReview(t, e)
			}
			if err := e.Action(id, mode); err != nil || len(e.db.ReviewCandidates) != 0 || task.ReviewSource != 0 || confirm() == nil {
				t.Fatal(err)
			}
			if mode == "retry" && task.Feedback != "" {
				t.Fatal("review infrastructure failure became model instructions")
			}
			callSnapshot(t, e)
		})
	}
}

func TestReviewCandidateCapacityNeverRequeuesPaidWork(t *testing.T) {
	e, _, m := failedReview(t)
	first := e.db.Tasks[0]
	for i := 1; i < maxReviewCandidates; i++ {
		job := *first
		job.ID = fmt.Sprintf("%016x", i)
		job.Key = digest(job.ID)
		job.Branch = "forgepilot/" + job.ID
		c := e.db.ReviewCandidates[first.ID]
		c.Digest = c.checksum(&job)
		e.db.ReviewCandidates[job.ID] = c
		e.db.Tasks = append(e.db.Tasks, &job)
	}
	if err := e.Create(first.Repo, "unrelated job", "test when full"); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) {
		t.Fatal("not dispatched")
	}
	job := e.db.Tasks[0]
	if job.Status != "failed" || !strings.Contains(job.Error, "未能保留") || len(e.db.ReviewCandidates) != maxReviewCandidates || job.Attempt != 1 || job.Max <= 1 || e.step(t.Context()) || m.tests != 2 {
		t.Fatal(job.Status, job.Error)
	}
	callSnapshot(t, e)
}

func TestReviewCandidateRejectsStorageDamage(t *testing.T) {
	e, _, _ := failedReview(t)
	if e.UpdateSettings(policyPatch(t, e, `{"workflow":{"pause_review_failure":null}}`)) == nil {
		t.Fatal("null policy accepted")
	}
	for _, queued := range []bool{false, true} {
		if queued {
			enqueueReview(t, e)
		}
		raw := callSnapshot(t, e)
		for _, mutate := range []func(*State, *Task, *reviewCandidate){
			func(s *State, _ *Task, _ *reviewCandidate) { s.Schema = 8 },
			func(s *State, j *Task, _ *reviewCandidate) { s.Schema, j.ReviewStop = 9, "" },
			func(_ *State, j *Task, _ *reviewCandidate) { j.Diff += "extra" },
			func(_ *State, j *Task, _ *reviewCandidate) { j.Title += "extra" },
			func(_ *State, j *Task, _ *reviewCandidate) { j.ReviewSource++ },
			func(_ *State, j *Task, _ *reviewCandidate) { j.ManualRepair = true },
			func(_ *State, j *Task, _ *reviewCandidate) { j.Archived = true },
			func(_ *State, _ *Task, c *reviewCandidate) { c.Changes["src/y"] = "new\r\n" },
			func(_ *State, _ *Task, c *reviewCandidate) { c.BaseSHA = strings.Repeat("f", 40) },
			func(_ *State, _ *Task, c *reviewCandidate) { c.AuthorizedRevision = "bad" },
			func(_ *State, _ *Task, c *reviewCandidate) { c.SourceAttempt++ },
			func(_ *State, j *Task, c *reviewCandidate) {
				c.InputBytes = agent.ReviewInputOverflow + 1
				c.Digest = c.checksum(j)
			},
			func(_ *State, j *Task, c *reviewCandidate) {
				c.Changes["src/y"] = strings.Repeat("&", maxReviewBytes/5)
				c.Digest = c.checksum(j)
			},
		} {
			s := readCallState(t, raw)
			job := s.Tasks[0]
			c := s.ReviewCandidates[job.ID]
			mutate(&s, job, &c)
			s.ReviewCandidates[job.ID] = c
			bad, err := json.Marshal(s)
			if err != nil || CheckState("live", bytes.NewReader(bad)) == nil {
				t.Fatal("accepted damaged candidate")
			}
		}
	}
}

func TestReviewCandidateMeasurementWireFormat(t *testing.T) {
	for _, raw := range []string{"null", "false", "0", "-1", "1.2", `"8192"`, "262146"} {
		var candidates reviewCandidates
		if json.Unmarshal([]byte(`{"a":{"review_input_bytes":`+raw+`}}`), &candidates) == nil {
			t.Fatal("invalid size", raw)
		}
	}
	for _, size := range []int{1, 8192, 256 << 10, agent.ReviewInputOverflow} {
		var candidates reviewCandidates
		if json.Unmarshal([]byte(fmt.Sprintf(`{"a":{"review_input_bytes":%d}}`, size)), &candidates) != nil ||
			int(candidates["a"].InputBytes) != size {
			t.Fatal("invalid round trip", size)
		}
	}
}

func TestReviewContextRetiresImpossibleGrant(t *testing.T) {
	for _, kind := range []string{"legacy", "measured", "mandatory-prompt", "overflow"} {
		t.Run(kind, func(t *testing.T) {
			e, _, m := failedReview(t)
			applyPolicy(t, e, `{"agents":{"reviewer":{"context_kib":8}}}`)
			job := e.db.Tasks[0]
			if c := e.db.ReviewCandidates[job.ID]; c.InputBytes <= 0 {
				t.Fatal("an outage did not record input size")
			}
			enqueueReview(t, e)
			// Reproduce a previously accepted, same-settings grant that
			// cannot fit. Earlier controllers lacked a size measurement.
			c := e.db.ReviewCandidates[job.ID]
			want := "增大上下文"
			switch kind {
			case "legacy":
				c.InputBytes = 0
				job.Description = strings.Repeat("检", 3900)
			case "measured":
				c.InputBytes = 9 << 10
			case "mandatory-prompt":
				c.InputBytes = 256 << 10
				want = "拆分任务"
			case "overflow":
				c.InputBytes = agent.ReviewInputOverflow
				want = "拆分任务"
			}
			c.Digest = c.checksum(job)
			e.db.ReviewCandidates[job.ID] = c
			if err := e.save(); err != nil {
				t.Fatal(err)
			}
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.find(job.ID).Status != "failed" || x.step(t.Context()) || e.step(t.Context()) ||
				len(f.requested) != 0 || len(m.calls) != 4 || m.tests != 1 {
				t.Fatal("unusable grant was not retired before dispatch")
			}
			for _, engine := range []*Engine{x, e} {
				task := engine.find(job.ID)
				draft := engine.db.ReviewCandidates[job.ID]
				q := reviewQuote(t, engine)
				if task.Status != "failed" || task.Attempt != 1 || task.ReviewSource != 0 || !draft.matches(task) ||
					draft.Digest != c.Digest || draft.AuthorizedRevision != "" || q.Revision != "" || q.Plan != nil ||
					!q.ContextBlocked || !strings.Contains(q.BlockedReason, want) || !strings.Contains(task.Error, want) ||
					engine.reserved != 0 || engine.db.Spent != job.Cost {
					t.Fatal("context stop altered the draft or left consent active", task.Status, task.Error, q)
				}
				callSnapshot(t, engine)
			}
		})
	}
}
