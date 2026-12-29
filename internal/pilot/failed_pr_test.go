package pilot

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

type failedPRReader struct {
	*recorder
	reads, full int
	during      func()
	err, limit  error
}

func (f *failedPRReader) Status(context.Context, string, int) (forge.Status, error) {
	f.full++
	return forge.Status{}, errors.New("unexpected checks or feedback read")
}

func (f *failedPRReader) RateLimit() error { return f.limit }

func (f *failedPRReader) PullIdentity(ctx context.Context, repo string, number int) (forge.Status, error) {
	f.reads++
	if _, bounded := ctx.Deadline(); !bounded || repo != "demo/checkout" || number != 9 {
		return forge.Status{}, errors.New("wrong target or missing deadline")
	}
	if f.during != nil {
		f.during()
	}
	return f.status, f.err
}

func failedPRJob(t *testing.T) (*Engine, *failedPRReader, *Task, *Task) {
	t.Helper()
	e, original, job, child := contextGoal(t)
	if !e.step(t.Context()) || job.Status != "pr_open" || job.Cost == 0 {
		t.Fatal("fixture PR was not published")
	}
	job.Head = strings.Repeat("b", 40)
	job.Files, job.Diff, job.Feedback, job.Summary = []string{"src/unsent"}, "unsent diff", "review", "unsent summary"
	job.fail("repair failed")
	f := &failedPRReader{recorder: original}
	f.status = taskSignal(job, "merged", "")
	f.status.BaseSHA = strings.Repeat("a", 40)
	e.forge = f
	if !e.canCheckFailedPR(job, goalVisibility{}) || e.dependenciesMet(child) {
		t.Fatal("invalid failed PR fixture")
	}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	return e, f, job, child
}

func TestSyncFailedPRTerminal(t *testing.T) {
	for _, state := range []string{"merged", "closed"} {
		t.Run(state, func(t *testing.T) {
			e, f, job, child := failedPRJob(t)
			f.status.State = state
			archived := state == "merged"
			if archived {
				if err := e.Action(job.ID, "archive"); err != nil {
					t.Fatal(err)
				}
			}
			_, operator, err := e.MintForRepos("operator", "operator", 1, []string{job.Repo})
			if err != nil {
				t.Fatal(err)
			}
			accounting := func(e *Engine, task *Task) string {
				return digest([]any{task.Cost, task.Attempt, task.Calls, task.PR, task.Number, task.Head, task.PathInfo,
					e.db.Bindings[task.ID], e.db.History[task.ID], e.db.PRs, e.db.Spent, e.db.RepoSpend})
			}
			before := accounting(e, job)
			message, err := e.SyncTaskPR(t.Context(), operator, job.ID)
			if err != nil || !strings.Contains(message, "仅核对") {
				t.Fatal(message, err)
			}
			verify := func(e *Engine) {
				t.Helper()
				current := e.find(job.ID)
				if current.Status != state || current.Archived != archived || current.Error != "" || current.Feedback != "" ||
					current.Diff != "" || current.Summary != message || !slices.Equal(current.Files, []string{"src/y"}) ||
					e.dependenciesMet(e.find(child.ID)) != (state == "merged") || e.canCheckFailedPR(current, nil) {
					t.Fatal("incorrect terminal task or dependency", current)
				}
				if _, err := e.SyncTaskPR(t.Context(), operator, job.ID); err == nil {
					t.Fatal("terminal task was eligible for another read")
				}
				if accounting(e, current) != before || f.reads != 1 || f.full != 0 || len(f.requested) != 1 || len(f.publications) != 1 {
					t.Fatal("identity, attempts, fees or external operations changed")
				}
			}
			verify(e)
			verify(reopenPublication(t, e, f, f))
		})
	}
}

func TestSyncFailedPRExplicitOnly(t *testing.T) {
	e, f, job, _ := failedPRJob(t)
	ctx := t.Context()
	e.EnableWebhooks()
	signal := webhook(1, "pr")
	signal.Number = job.Number
	sendSignal(t, e, signal)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("webhook admitted a failed task")
	}
	// A previously queued signal can become stale before it is processed.
	job.Status = "pr_open"
	if _, err := e.SyncTaskPR(ctx, AdminEntry(), job.ID); !errors.Is(err, errStalePR) || f.reads+f.full != 0 {
		t.Fatal("stale check fell through to ordinary PR sync", err)
	}
	sendSignal(t, e, signal)
	job.Status = "failed"
	e.webhookStep(ctx)
	if len(e.db.Webhooks) != 1 || e.db.Webhooks[0].Status != "unavailable" {
		t.Fatal("did not drop stale signal")
	}
	e.poll(ctx)
	if e.SyncPRs(ctx, "") != nil || e.SyncPRs(ctx, job.ID) == nil || f.reads != 0 || f.full != 0 {
		t.Fatal("automated or global sync read a failed task")
	}
	before := digest(e.db)
	f.status.State, f.status.MergeabilityUnknown = "open", true
	message, err := e.SyncTaskPR(ctx, AdminEntry(), job.ID)
	if err != nil || !strings.Contains(message, "仍开放") || f.reads != 1 || f.full != 0 ||
		job.Error != "repair failed" || digest(e.db) != before {
		t.Fatal("open PR changed failed task", message, err)
	}
}

func TestSyncFailedPRRejectsRemoteMismatch(t *testing.T) {
	e, f, job, child := failedPRJob(t)
	before, valid := digest(e.db), f.status
	for name, change := range map[string]func(*forge.Status){
		"repo":         func(s *forge.Status) { s.RepoID++ },
		"pr":           func(s *forge.Status) { s.PRID++ },
		"head":         func(s *forge.Status) { s.HeadSHA = s.BaseSHA },
		"head ref":     func(s *forge.Status) { s.HeadRef = "another" },
		"base ref":     func(s *forge.Status) { s.BaseRef = "develop" },
		"zero base":    func(s *forge.Status) { s.BaseSHA = strings.Repeat("0", 40) },
		"zero head":    func(s *forge.Status) { s.HeadSHA = strings.Repeat("0", 40) },
		"missing base": func(s *forge.Status) { s.BaseSHA = "" },
		"unknown":      func(s *forge.Status) { s.State = "" },
		"ci":           func(s *forge.Status) { s.State = "failed" },
		"inconsistent": func(s *forge.Status) { s.MergeabilityUnknown = true },
		"feedback":     func(s *forge.Status) { s.ChangesRequested = true },
		"unavailable":  func(s *forge.Status) { f.err = errors.New("private diagnostic") },
		"limited":      func(s *forge.Status) { f.err = forge.ErrRateLimited },
	} {
		t.Run(name, func(t *testing.T) {
			f.status, f.err = valid, nil
			change(&f.status)
			reads := f.reads
			message, err := e.SyncTaskPR(t.Context(), AdminEntry(), job.ID)
			if err == nil || strings.Contains(err.Error(), "private diagnostic") || message != "" || digest(e.db) != before ||
				e.dependenciesMet(child) || f.reads != reads+1 || f.full != 0 {
				t.Fatal("untrusted status was accepted", message, err)
			}
		})
	}
}

func TestSyncFailedPRAdmission(t *testing.T) {
	e, f, job, child := failedPRJob(t)
	ctx := t.Context()
	deny := func(t *testing.T, actor AccessEntry) {
		t.Helper()
		before := digest(e.db)
		if _, err := e.SyncTaskPR(ctx, actor, job.ID); err == nil || digest(e.db) != before || f.full+f.reads != 0 {
			t.Fatal("unauthorized or ineligible sync made a remote read or write", err)
		}
	}
	for _, role := range []string{"viewer", "approver"} {
		_, actor, err := e.MintToken("reader-"+role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		deny(t, actor)
	}
	other := e.cfg.Repos[0]
	other.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, other)
	_, actor, err := e.MintForRepos("unrelated", "operator", 1, []string{other.Name})
	if err != nil {
		t.Fatal(err)
	}
	deny(t, actor)
	root := AdminEntry()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.SyncTaskPR(cancelled, root, job.ID); err == nil || f.reads+f.full != 0 {
		t.Fatal("read after cancellation")
	}
	f.limit = forge.ErrRateLimited
	deny(t, root)
	f.limit = nil
	for name, block := range map[string]func(){
		"active":                func() { e.active[job.ID] = func() {} },
		"pending":               func() { e.db.Pending[job.ID] = forge.Publication{} },
		"proof":                 func() { e.db.Proofs[job.ID] = forge.PublicationProof{Stage: "ready"} },
		"approval":              func() { job.ApprovalID = "waiting" },
		"journal":               func() { job.JournalDigest = digest(1) },
		"zero SHA":              func() { job.Head = strings.Repeat("0", 40) },
		"no identity":           func() { delete(e.db.Bindings, job.ID) },
		"invalid URL":           func() { job.PR += "0" },
		"disabled":              func() { e.cfg.Disabled = []string{job.Repo} },
		"retargeted":            func() { e.cfg.Repos[0].Base = "other" },
		"hidden published path": func() { job.PathInfo.Published = []string{"other/file"} },
		"hidden goal":           func() { child.Files = []string{"other/file"} },
		"changed scope":         func() { e.cfg.Repos[0].ExcludePaths = []string{"src/other/"} },
		"restore":               func() { e.db.RestoreReview = restoreMarker() },
		"storage":               func() { e.fault = errors.New("storage") },
		"demo":                  func() { e.db.Mode = "demo" },
	} {
		t.Run(name, func(t *testing.T) {
			task, dependent, binding, repo := *job, *child, e.db.Bindings[job.ID], e.cfg.Repos[0]
			block()
			if e.canCheckFailedPR(job, nil) {
				t.Fatal("unsafe task marked eligible")
			}
			deny(t, root)
			*job, *child, e.db.Bindings[job.ID], e.cfg.Repos[0] = task, dependent, binding, repo
			e.db.RestoreReview, e.db.Mode, e.cfg.Disabled, e.fault = RestoreReview{}, "live", nil, nil
			delete(e.active, job.ID)
			delete(e.db.Pending, job.ID)
			delete(e.db.Proofs, job.ID)
		})
	}
}

func TestSyncFailedPRConcurrentChanges(t *testing.T) {
	for _, name := range []string{"archive", "retry", "settings", "revoke", "cancel", "binding", "write error"} {
		t.Run(name, func(t *testing.T) {
			e, f, job, child := failedPRJob(t)
			_, actor, err := e.MintForRepos("operator", "operator", 1, []string{job.Repo})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var expected string
			f.during = func() {
				if _, err := e.SyncTaskPR(ctx, actor, job.ID); err == nil || e.SyncPRs(ctx, "") == nil {
					t.Fatal("parallel sync was not rejected")
				}
				switch name {
				case "archive", "retry":
					if err := e.Action(job.ID, name); err != nil {
						t.Fatal(err)
					}
				case "settings":
					applyPolicy(t, e, `{"workers":4}`)
				case "revoke":
					if err := e.RevokeToken(actor.ID); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "binding":
					e.db.Bindings[job.ID] = PullIdentity{RepoID: 99, PRID: 123}
				case "write error":
					e.path = filepath.Join(e.path, "unwritable.json")
				}
				expected = digest(job)
			}
			if message, err := e.SyncTaskPR(ctx, actor, job.ID); err == nil || message != "" || digest(job) != expected ||
				e.dependenciesMet(child) || f.reads != 1 || f.full != 0 {
				t.Fatal("late result changed task", message, err)
			}
			if name == "write error" {
				if !e.db.Paused || e.fault == nil {
					t.Fatal("expected storage fault")
				}
				if current := reopenPublication(t, e, f, f).find(job.ID); digest(current) != expected {
					t.Fatal("failed write changed durable task")
				}
			}
		})
	}
}
