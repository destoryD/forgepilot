package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Copy durable bytes at a precise point during a fake generation. An isolated
// volume lets the original worker settle normally while a second service
// boots from the exact state visible to a process killed at that point.
func callSnapshot(t *testing.T, e *Engine) []byte {
	t.Helper()
	raw, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	return raw
}

func readCallState(t *testing.T, raw []byte) State {
	t.Helper()
	var db State
	if err := json.Unmarshal(raw, &db); err != nil {
		t.Fatal(err)
	}
	return db
}

func encodeCallState(t *testing.T, db State) []byte {
	t.Helper()
	raw, err := json.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func bootCallSnapshot(t *testing.T, e *Engine, raw []byte) (*Engine, *recorder) {
	t.Helper()
	cfg := e.defaults
	cfg.Data = t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	f := &recorder{}
	x, err := Open(cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	return x, f
}

func callJob(t *testing.T, e *Engine) (context.Context, Task) {
	t.Helper()
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("no task claimed")
	}
	t.Cleanup(e.active[job.ID])
	return sub, job
}

func snapshotWriter(t *testing.T, e *Engine) []byte {
	t.Helper()
	ctx, job := callJob(t, e)
	var raw []byte
	err := e.invoke(ctx, job, job.dispatch.route(job.Feedback != "").writer, func(Models) (agent.Usage, error) {
		raw = callSnapshot(t, e)
		for _, view := range []string{"full", "summary", "report"} {
			public, err := e.StateView(AdminEntry(), view, "")
			if err != nil || bytes.Contains(public.Body, []byte("inflight_calls")) || bytes.Contains(public.Body, []byte("attempt_started_at")) {
				t.Fatal("private registration in dashboard", view, err)
			}
		}
		return agent.Usage{Input: 100}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func checkCallSpend(t *testing.T, want float64, values ...float64) {
	t.Helper()
	for _, v := range values {
		if math.Abs(v-want) > 1e-12 {
			t.Fatalf("got $%g want $%g", v, want)
		}
	}
}

func TestCallRecoveryDurableSettlementAndManualRetry(t *testing.T) {
	e, _ := liveHarness(t)
	raw := snapshotWriter(t, e)
	db := readCallState(t, raw)
	if len(db.Inflight) != 1 || len(db.Tasks[0].Calls) != 0 || db.Spent != 0 {
		t.Fatal("registration and settlement were not separate durable writes")
	}
	item := db.Inflight[0]
	want := e.cfg.route(false).writer.callEstimate()
	if item.Attempt != 1 || item.Name != "主 Agent" || item.Slot != "main" || item.Stage != "code" || item.Estimate != want || item.Fallback || item.Model != "test" || item.Provider != "default" {
		t.Fatal(item)
	}
	if b, _ := json.Marshal(item); bytes.Contains(b, []byte("expected behavior")) || bytes.Contains(b, []byte("example.invalid")) || bytes.Contains(b, []byte("fix y")) {
		t.Fatal("private task or credentials in intent")
	}
	actual := readCallState(t, callSnapshot(t, e))
	if len(actual.Inflight) != 0 || len(actual.Tasks[0].Calls) != 1 || actual.Tasks[0].Calls[0].Estimated || actual.Tasks[0].Calls[0].Status != "ok" {
		t.Fatal("ordinary settlement corrupted")
	}
	checkCallSpend(t, .0001, actual.Spent, actual.RoleSpend["main"], actual.RepoSpend[item.Repo])
	for range 2 {
		x, f := bootCallSnapshot(t, e, raw)
		job := x.find(item.TaskID)
		if job.Status != "failed" || !strings.Contains(job.Error, "手动重试") || len(job.Calls) != 1 || len(x.db.Inflight) != 0 || len(x.db.Pending) != 0 || x.step(t.Context()) || len(f.requested) != 0 || len(f.publications) != 0 {
			t.Fatal("uncertain call was retried", job)
		}
		rec := job.Calls[0]
		h := attemptList(t, x, job.ID, 1)[0]
		if !rec.Estimated || rec.Status != "failed" || !rec.Time.Equal(item.Started) || rec.Usage != (agent.Usage{}) || rec.Model != item.Model || rec.Name != item.Name || rec.Attempt != item.Attempt || !h.Estimated || h.Status != "interrupted" || h.Failure == "" || h.Calls != 1 || h.Replay {
			t.Fatal(rec, h)
		}
		checkCallSpend(t, want, job.Cost, rec.Cost, h.Cost, x.db.Spent, x.db.RepoSpend[item.Repo], x.db.RoleSpend["main"])
		raw = callSnapshot(t, x)
		if err := x.Action(job.ID, "retry"); err != nil {
			t.Fatal(err)
		}
		if !x.step(t.Context()) || len(f.requested) != 1 || f.requested[0].Feedback != "" || len(f.publications) != 1 || job.Status != "pr_open" || job.Attempt != 2 || len(job.Calls) != 3 || len(x.db.Inflight) != 0 {
			t.Fatal("explicit retry failed", job)
		}
		checkCallSpend(t, want+.00015, job.Cost, x.db.Spent)
	}
}

func TestCallRecoveryPreservesPreviousPRAndFeedback(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"repair":{"enabled":true,"model":"repair-test","input_per_million_usd":3}}}`)
	e.step(t.Context())
	job := e.db.Tasks[0]
	if job.Status != "pr_open" {
		t.Fatal(job)
	}
	f.status = taskSignal(job, "changes_requested", "please handle y")
	if err := e.SyncPRs(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	job.Next = time.Time{}
	raw := snapshotWriter(t, e)
	x, xf := bootCallSnapshot(t, e, raw)
	got := x.find(job.ID)
	xf.status = f.status
	if x.step(t.Context()) || len(xf.publications) > 0 || got.Status != "failed" || got.PR != job.PR || got.Head != job.Head || got.Branch != job.Branch || got.Number != 9 || len(got.PathInfo.Published) == 0 || got.Attempt != 2 || len(got.Calls) != 3 || !got.Calls[2].Estimated || got.Calls[2].Model != "repair-test" {
		t.Fatal(got)
	}
	checkCallSpend(t, x.cfg.route(true).writer.callEstimate(), x.db.RoleSpend["repair"])
	if err := x.Action(got.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	if !x.step(t.Context()) || len(xf.publications) != 1 || x.db.PRs != 1 || got.Number != 9 || got.Status != "pr_open" || len(xf.requested) != 1 || !strings.Contains(xf.requested[0].Feedback, "please handle y") {
		t.Fatal("lost PR or previous review feedback", got)
	}
	p := xf.publications[0]
	if p.ExpectedPR != 9 || p.ExpectedHead != job.Head || p.Branch != job.Branch {
		t.Fatal("did not update the original PR")
	}
}

type captureReview struct {
	*recorder
	path string
	raw  []byte
}

func (f *captureReview) Review(ctx context.Context, req agent.Task, p agent.Proposal) (agent.Review, error) {
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return agent.Review{}, err
	}
	f.raw = raw
	return f.recorder.Review(ctx, req, p)
}

func TestCallRecoveryDuringReviewDoesNotAuthorizePublication(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	adapter := &captureReview{recorder: f, path: e.path}
	e.models = adapter
	if !e.step(t.Context()) || e.db.Tasks[0].Status != "awaiting_approval" || len(e.db.Inflight) != 0 {
		t.Fatal("ordinary approval path failed")
	}
	x, xf := bootCallSnapshot(t, e, adapter.raw)
	job := x.db.Tasks[0]
	h := attemptList(t, x, job.ID, 1)[0]
	if job.Status != "failed" || len(job.Calls) != 2 || !job.Calls[1].Estimated || job.Calls[0].Estimated || job.ApprovalID != "" || len(x.db.Pending) != 0 || job.JournalDigest != "" || h.Diff == "" || h.Review != "" || h.Calls != 2 || h.PR != 0 || x.step(t.Context()) {
		t.Fatal("unsettled review was mistaken for approval", job, h)
	}
	checkCallSpend(t, .0001, x.db.RoleSpend["main"])
	checkCallSpend(t, e.cfg.route(false).after[0].callEstimate(), x.db.RoleSpend["reviewer"])
	if err := x.Action(job.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	if !x.step(t.Context()) || job.Status != "awaiting_approval" || len(xf.publications) != 0 {
		t.Fatal("fresh verification and approval required")
	}
	if err := x.Decide(job.ID, job.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	y, yf := bootCallSnapshot(t, e, callSnapshot(t, x))
	if !y.step(t.Context()) || len(yf.publications) != 1 || len(yf.requested) != 0 || len(y.db.Inflight) != 0 || y.db.Spent != x.db.Spent {
		t.Fatal("publication replay changed model accounting")
	}
}

func TestCallRecoveryFallbackChargesOnlyUnsettledPart(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"secondary","input_per_million_usd":2,"output_per_million_usd":2}}}}`)
	ctx, job := callJob(t, e)
	writer := job.dispatch.route(false).writer
	n := 0
	var raw []byte
	err := e.invoke(ctx, job, writer, func(Models) (agent.Usage, error) {
		n++
		if n == 1 {
			return agent.Usage{Input: 100}, context.DeadlineExceeded
		}
		raw = callSnapshot(t, e)
		return agent.Usage{Input: 300}, nil
	})
	if err != nil || n != 2 || len(e.db.Inflight) != 0 {
		t.Fatal(n, err)
	}
	x, _ := bootCallSnapshot(t, e, raw)
	calls := x.find(job.ID).Calls
	if len(calls) != 2 || calls[0].Estimated || calls[0].Status != "failed" || !calls[1].Fallback || !calls[1].Estimated || calls[1].Model != "secondary" || x.step(t.Context()) {
		t.Fatal(calls)
	}
	checkCallSpend(t, writer.fallback().callEstimate(), calls[1].Cost)
	checkCallSpend(t, .0001+calls[1].Cost, x.db.Spent, x.db.RoleSpend["main"], x.db.RepoSpend[job.Repo], attemptList(t, x, job.ID, 1)[0].Cost)
}

func TestCallRecoveryEstimatedUsageIsAlreadySettled(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"secondary"}}}}`)
	ctx, job := callJob(t, e)
	writer := job.dispatch.route(false).writer
	calls := 0
	err := e.invoke(ctx, job, writer, func(Models) (agent.Usage, error) {
		calls++
		if calls == 1 {
			return agent.Usage{Input: 100, Output: 10, Estimated: true}, context.DeadlineExceeded
		}
		return agent.Usage{Input: 20, Output: 30}, nil
	})
	if err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	for _, engine := range []*Engine{e, x} {
		records := engine.find(job.ID).Calls
		a := attemptList(t, engine, job.ID, 1)[0]
		if len(engine.db.Inflight) != 0 || len(records) != 2 || !records[0].Estimated || records[0].Usage.Estimated ||
			records[1].Estimated || !records[1].Fallback || !a.Estimated || a.Calls != 2 {
			t.Fatal("estimate flag was lost or propagated to an unrelated call", records, a)
		}
		checkCallSpend(t, .00016, a.Cost, engine.db.Spent, engine.db.RoleSpend["main"])
	}
	if x.find(job.ID).Status != "queued" {
		t.Fatal("estimated usage was mistaken for an unsettled call")
	}
}

func TestCallRecoveryUTCDayRollover(t *testing.T) {
	e, _ := liveHarness(t)
	db := readCallState(t, snapshotWriter(t, e))
	prior := now().Add(-24 * time.Hour)
	db.Day = prior.Format(time.DateOnly)
	db.Inflight[0].Started = prior
	db.Inflight[0].AttemptStarted = prior
	db.History[db.Tasks[0].ID][0].Started = prior
	for _, created := range []time.Time{prior, now()} {
		db.Tasks[0].Created = created
		raw := encodeCallState(t, db)
		for range 2 {
			x, _ := bootCallSnapshot(t, e, raw)
			job := x.db.Tasks[0]
			if job.Status != "failed" || !job.Calls[0].Time.Equal(prior) || x.db.Day == db.Day {
				t.Fatal(job)
			}
			checkCallSpend(t, 0, x.db.Spent, x.db.RoleSpend["main"], x.db.RepoSpend[job.Repo])
			checkCallSpend(t, db.Inflight[0].Estimate, job.Cost, attemptList(t, x, job.ID, 1)[0].Cost)
			raw = callSnapshot(t, x)
		}
	}
}

func TestCallRecoveryParallelPartialAndCancelled(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true},"specialists":[{"name":"A","stage":"plan","enabled":true,"parallel":true,"input_per_million_usd":2},{"name":"B","stage":"plan","enabled":true,"parallel":true,"input_per_million_usd":3}]}}`)
	ctx, job := callJob(t, e)
	roles := job.dispatch.route(false).before
	if len(roles) != 3 {
		t.Fatal(roles)
	}
	ready := make(chan string, len(roles))
	done := make(chan error, len(roles))
	release := make([]chan struct{}, len(roles))
	deadline := time.After(10 * time.Second)
	for i, r := range roles {
		release[i] = make(chan struct{})
		go func() {
			done <- e.invoke(ctx, job, r, func(Models) (agent.Usage, error) {
				ready <- r.name
				select {
				case <-release[i]:
					if err := ctx.Err(); err != nil {
						return agent.Usage{}, err
					}
					return agent.Usage{Input: 100}, nil
				case <-t.Context().Done():
					return agent.Usage{}, context.Canceled
				}
			})
		}()
	}
	for range roles {
		select {
		case <-ready:
		case err := <-done:
			t.Fatal("ended before all roles registered", err)
		case <-deadline:
			t.Fatal("parallel registration timed out")
		}
	}
	if db := readCallState(t, callSnapshot(t, e)); len(db.Inflight) != 3 {
		t.Fatal("lost simultaneous calls", db.Inflight)
	}
	close(release[0])
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline:
		t.Fatal("first call blocked by siblings")
	}
	// Reconfigure names and prices while the old worker is running.
	applyPolicy(t, e, `{"agents":{}}`)
	partial := callSnapshot(t, e)
	if db := readCallState(t, partial); len(db.Inflight) != 2 || len(db.Tasks[0].Calls) != 1 || db.Tasks[0].Calls[0].Name != "规划" {
		t.Fatal("not an atomic partial settlement")
	}
	if err := e.Action(job.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	// Keep workers in their callbacks until the cancellation is durable.
	cancelled := callSnapshot(t, e)
	close(release[1])
	close(release[2])
	for range 2 {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("non-crash cancellation ignored")
			}
		case <-deadline:
			t.Fatal("cancellation blocked")
		}
	}
	if len(e.db.Inflight) != 0 || e.db.Spent != .0001 {
		t.Fatal("ordinary cancellation should not create estimates")
	}
	for status, raw := range map[string][]byte{"failed": partial, "cancelled": cancelled} {
		x, _ := bootCallSnapshot(t, e, raw)
		got := x.find(job.ID)
		h := attemptList(t, x, job.ID, 1)[0]
		if got.Status != status || (status == "cancelled") != (h.Status == "cancelled") || len(got.Calls) != 3 || got.Calls[0].Estimated || !got.Calls[1].Estimated || !got.Calls[2].Estimated || !h.Estimated || h.Calls != 3 || x.step(t.Context()) {
			t.Fatal(got, h)
		}
		checkCallSpend(t, .0001, x.db.RoleSpend["planner"])
		a, b := roles[1].callEstimate(), roles[2].callEstimate()
		checkCallSpend(t, a, x.db.RoleSpend["specialist:1"])
		checkCallSpend(t, b, x.db.RoleSpend["specialist:2"])
		checkCallSpend(t, .0001+a+b, x.db.Spent, got.Cost, h.Cost, x.db.RepoSpend[job.Repo])
	}
}

func TestCallRecoverySameRoleDifferentTasks(t *testing.T) {
	e, _ := liveHarness(t)
	if err := e.Create("demo/checkout", "other task", ""); err != nil {
		t.Fatal(err)
	}
	ctx, a := callJob(t, e)
	other, b := callJob(t, e)
	var both, one []byte
	err := e.invoke(ctx, a, a.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		err := e.invoke(other, b, b.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
			both = callSnapshot(t, e)
			return agent.Usage{Input: 200}, nil
		})
		one = callSnapshot(t, e)
		return agent.Usage{Input: 100}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, both)
	y, _ := bootCallSnapshot(t, e, one)
	if x.find(a.ID).Status != "failed" || x.find(b.ID).Status != "failed" || y.find(a.ID).Status != "failed" || y.find(b.ID).Status != "queued" || y.find(b.ID).Calls[0].Estimated {
		t.Fatal("one completion removed the other task's receipt")
	}
	unit := a.dispatch.route(false).writer.callEstimate()
	checkCallSpend(t, unit*2, x.db.Spent, x.db.RoleSpend["main"])
	checkCallSpend(t, unit+.0002, y.db.Spent, y.db.RoleSpend["main"])
	checkCallSpend(t, .0003, e.db.Spent, e.db.RoleSpend["main"])
}

func TestCallRecoverySeparateGoalPlanning(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	if err := e.Create("test/project", "independent task", ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	offer, _, err := e.startPlan(ctx, cancel, planningRequest(t, e))
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshotWriter(t, e)
	for range 2 {
		x, _ := bootCallSnapshot(t, e, raw)
		if len(x.db.Plans) != 1 || x.db.Plans[0].Call.Status != "interrupted" || !x.db.Plans[0].Estimated || x.db.Tasks[0].Status != "failed" || x.step(t.Context()) {
			t.Fatal("goal and task recoveries were not independent")
		}
		writer := e.cfg.route(false).writer.callEstimate()
		checkCallSpend(t, offer.Estimate, x.db.RoleSpend["planner"])
		checkCallSpend(t, writer, x.db.RoleSpend["main"], x.db.Tasks[0].Cost)
		checkCallSpend(t, writer+offer.Estimate, x.db.Spent, x.db.RepoSpend["test/project"])
		raw = callSnapshot(t, x)
	}
}

func TestCallRecoveryStorageFailures(t *testing.T) {
	for _, before := range []bool{true, false} {
		e, _ := liveHarness(t)
		ctx, job := callJob(t, e)
		good, bad := e.path, filepath.Join(t.TempDir(), "missing", "live.json")
		if before {
			e.path = bad
		}
		invoked := false
		err := e.invoke(ctx, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
			invoked = true
			e.path = bad
			return agent.Usage{Output: 10}, nil
		})
		if err == nil || e.fault == nil || !e.db.Paused || invoked == before {
			t.Fatal("fault did not close admission", err, invoked)
		}
		e.path = good
		x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
		if before {
			if x.db.Spent != 0 || x.find(job.ID).Status != "queued" || len(x.find(job.ID).Calls) != 0 {
				t.Fatal("preflight failure created a charge")
			}
		} else {
			if x.find(job.ID).Status != "failed" || !x.find(job.ID).Calls[0].Estimated {
				t.Fatal("lost durable preflight after settlement write failure")
			}
			checkCallSpend(t, job.dispatch.route(false).writer.callEstimate(), x.db.Spent)
		}
	}
}

func TestCallRecoveryRejectsInvalidRegistrations(t *testing.T) {
	e, _ := liveHarness(t)
	raw := snapshotWriter(t, e)
	for name, mute := range map[string]func(*State){
		"legacy":            func(s *State) { s.Schema = 3; omitClaimSettings(s) },
		"demo":              func(s *State) { s.Mode = "demo"; omitClaimSettings(s) },
		"duplicate":         func(s *State) { s.Inflight = append(s.Inflight, s.Inflight[0]) },
		"orphan":            func(s *State) { s.Inflight[0].TaskID = "unknown" },
		"stale":             func(s *State) { s.Inflight[0].Attempt++ },
		"dispatch":          func(s *State) { s.Inflight[0].AttemptStarted = now().Add(time.Second) },
		"time":              func(s *State) { s.Inflight[0].Started = time.Time{} },
		"repo":              func(s *State) { s.Inflight[0].Repo = "wrong/repo" },
		"slot":              func(s *State) { s.Inflight[0].Slot = "specialist:1" },
		"role":              func(s *State) { s.Inflight[0].Name = "规划" },
		"provider":          func(s *State) { s.Inflight[0].Provider = "https://example.invalid" },
		"model":             func(s *State) { s.Inflight[0].Model = "" },
		"cost":              func(s *State) { s.Inflight[0].Estimate = 0 },
		"unpaired fallback": func(s *State) { s.Inflight[0].Fallback = true },
		"replay":            func(s *State) { s.History[s.Tasks[0].ID][0].Replay = true },
		"already settled": func(s *State) {
			job := s.Tasks[0]
			job.Calls = []CallRecord{{Name: "主 Agent", Stage: "code", Status: "ok", Attempt: 1}}
			s.History[job.ID][0].Calls = 1
		},
		"publishing": func(s *State) {
			job := s.Tasks[0]
			s.Pending = map[string]forge.Publication{job.ID: {Repo: job.Repo, Base: job.Base, Branch: job.Branch, Changes: map[string]string{"src/y": "new"}, PreparedAt: now()}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := readCallState(t, raw)
			mute(&db)
			if err := CheckState(db.Mode, bytes.NewReader(encodeCallState(t, db))); err == nil {
				t.Fatal("invalid registration accepted")
			}
		})
	}
	legacy := readCallState(t, raw)
	legacy.Schema = 3
	omitClaimSettings(&legacy)
	legacy.Inflight = nil
	x, _ := bootCallSnapshot(t, e, encodeCallState(t, legacy))
	if x.db.Spent != 0 || x.db.Tasks[0].Status != "queued" {
		t.Fatal("charged an unregistered pre-upgrade task")
	}
}
