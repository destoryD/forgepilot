package pilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type checkedIssues struct {
	Forge
	count  atomic.Int32
	before func(int, *forge.Issue) error
}

func (f *checkedIssues) CheckIssue(ctx context.Context, repo, label string, number int) (forge.Issue, error) {
	n := int(f.count.Add(1))
	if _, ok := ctx.Deadline(); !ok || repo != "demo/checkout" || label != "forgepilot" || number != 9 {
		return forge.Issue{}, errors.New("unexpected issue request")
	}
	item, err := f.Forge.CheckIssue(ctx, repo, label, number)
	if err == nil && f.before != nil {
		err = f.before(n, &item)
	}
	return item, err
}

func noIssueWork(t *testing.T, e *Engine, j *Task) {
	t.Helper()
	if len(e.db.Inflight) != 0 || len(e.active) != 0 || len(e.allowance.seats) != 0 || len(e.allowance.claims) != 0 ||
		e.reserved != 0 || len(e.db.Pending) != 0 || len(e.db.Proofs) != 0 || j.JournalDigest != "" || j.ApprovalID != "" {
		t.Fatal("issue guard retained a reservation, intent or approval", j.Status)
	}
}

func TestIssueGuardUnpaidRescan(t *testing.T) {
	for _, mode := range []string{"withdrawn", "title", "body", "wrong-number"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			task := e.db.Tasks[0]
			reader := &checkedIssues{Forge: f, before: func(_ int, item *forge.Issue) error {
				switch mode {
				case "withdrawn":
					return forge.ErrIssueChanged
				case "title":
					item.Title = "new untrusted text"
				case "body":
					item.Body = "new untrusted text"
				case "wrong-number":
					item.Number = 90
				}
				return nil
			}}
			e.forge = reader
			detail, err := e.TaskDetail(AdminEntry(), task.ID, "")
			if err != nil || !bytes.Contains(detail.Body, []byte(`"issue_guard":"preflight"`)) || reader.count.Load() != 0 {
				t.Fatal("detail didn't stay local")
			}
			if !e.step(t.Context()) || task.Status != "cancelled" || task.Error == "" || e.holdsTaskKey(task) ||
				len(f.requested) != 0 || len(f.publications) != 0 || len(task.Calls) != 0 || e.db.Spent != 0 || e.db.Today != 1 || e.db.PRs != 0 ||
				reader.count.Load() != 1 || e.db.History[task.ID][0].Status != "cancelled" {
				t.Fatal(task.Status, task.Error)
			}
			if bytes.Contains(callSnapshot(t, e), []byte("new untrusted text")) {
				t.Fatal("unverified issue text entered state")
			}
			noIssueWork(t, e, task)
			f.issueTitle = "approved new task"
			x := reopenPublication(t, e, f, f)
			if n, err := x.Scan(t.Context(), "issue"); n != 1 || err != nil || x.db.Today != 2 {
				t.Fatal(n, err)
			}
			if x.Action(task.ID, "retry") == nil {
				t.Fatal("old task duplicated after rescan")
			}
			if !x.step(t.Context()) || len(f.requested) != 1 || f.requested[0].Title != "#9 approved new task" || x.db.Tasks[0].Status != "pr_open" {
				t.Fatal("fresh authorization failed")
			}
		})
	}
}

func TestIssueGuardStopAfterCharge(t *testing.T) {
	for _, stage := range []int{2, 3} {
		for _, reason := range []string{"edited", "rate", "timeout"} {
			t.Run(fmt.Sprintf("%d-%s", stage, reason), func(t *testing.T) {
				e, f := liveHarness(t)
				applyPolicy(t, e, `{"require_approval":true,"agents":{"reviewer":{"fallback":{"model":"extra"}}}}`)
				job := e.db.Tasks[0]
				reader := &checkedIssues{Forge: f, before: func(n int, item *forge.Issue) error {
					if n != stage {
						return nil
					}
					switch reason {
					case "edited":
						item.Body = "not authorized"
					case "rate":
						return &forge.RateLimitError{RetryAt: now().Add(time.Minute)}
					case "timeout":
						return context.DeadlineExceeded
					}
					return nil
				}}
				e.forge = reader
				if !e.step(t.Context()) || job.Status != "failed" || job.Cost == 0 || len(job.Calls) != stage-1 ||
					int(reader.count.Load()) != stage || !e.holdsTaskKey(job) || len(f.publications) != 0 || len(f.requested) != 1 || e.step(t.Context()) {
					t.Fatal("paid work retried or submitted", job.Status, job.Error, len(job.Calls), reader.count.Load())
				}
				noIssueWork(t, e, job)
				x := reopenPublication(t, e, reader, f)
				if n, err := x.Scan(t.Context(), "issue"); n != 0 || err != nil || x.step(t.Context()) || x.db.Spent != job.Cost {
					t.Fatal("lost fee or key", err)
				}
			})
		}
	}
}

func TestIssueGuardDenialBeforeResend(t *testing.T) {
	for _, mode := range []string{"rotate-401", "rotate-403", "rotate-429", "backoff", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			check := &checkedIssues{Forge: f, before: func(n int, item *forge.Issue) error {
				if n > 1 {
					return forge.ErrIssueChanged
				}
				return nil
			}}
			e.forge = check
			policy := ""
			code := 429
			var pool *agent.KeyPool
			if strings.HasPrefix(mode, "rotate") {
				pool = mustModelPool(t, "unused-key", "next-key")
				e.SetProviderPools(map[string]*agent.KeyPool{"default": pool})
				if mode == "rotate-401" {
					code = 401
				}
				if mode == "rotate-403" {
					code = 403
				}
			} else if mode == "backoff" {
				policy = `,"rate_limit_retries":1,"retry_delay_seconds":1`
			} else {
				code = 503
			}
			applyPolicy(t, e, `{"agents":{"main":{"timeout_seconds":18,"fallback":{"model":"standby"}`+policy+`}}}`)
			var calls int
			e.models = &agent.Client{APIKey: "unused-key", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("provider private"))}, nil
			})}}
			job := e.db.Tasks[0]
			if !e.step(t.Context()) || calls != 1 || check.count.Load() != 2 || job.Status != "cancelled" || len(job.Calls) != 1 ||
				job.Calls[0].Status != "failed" || job.Calls[0].RateLimitRetries != 0 || len(f.publications) != 0 || job.Cost != 0 {
				t.Fatal(calls, check.count.Load(), job.Status, job.Error, job.Calls)
			}
			if pool != nil && (pool.Health().Switches != 0 || pool.Health().Preferred != 1) {
				t.Fatal("blocked rotation counted as a switch")
			}
			noIssueWork(t, e, job)
		})
	}
}

func TestIssueGuardPreflightFailureAndRate(t *testing.T) {
	for _, mode := range []string{"limited", "transport", "denied", "old", "disabled", "label-changed"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			job := e.db.Tasks[0]
			until := now().Add(time.Minute)
			applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"backup"}}}}`)
			check := &checkedIssues{Forge: f, before: func(n int, item *forge.Issue) error {
				switch mode {
				case "limited":
					return &forge.RateLimitError{RetryAt: until}
				case "transport":
					return fmt.Errorf("private response: %w", context.DeadlineExceeded)
				case "denied":
					return forge.ErrIssueDenied
				case "label-changed":
					e.mu.Lock()
					e.cfg.Label = "new"
					e.mu.Unlock()
				}
				return nil
			}}
			if mode == "old" {
				job.IssueNumber = 0
			}
			if mode == "disabled" {
				e.cfg.Scanners = []string{"todo"}
			}
			e.forge = check
			if !e.step(t.Context()) || len(job.Calls) > 0 || len(f.requested) > 0 || check.count.Load() > 1 || len(f.publications) > 0 {
				t.Fatal(mode, "issued a request")
			}
			noIssueWork(t, e, job)
			switch mode {
			case "denied":
				if job.Status != "failed" || !e.holdsTaskKey(job) || job.Error != errIssueDenied.Error() || check.count.Load() != 1 {
					t.Fatal("credential failure incorrectly released task", job.Status)
				}
			case "limited":
				if job.Status != "queued" || job.Attempt != 0 || !job.Next.Equal(until) {
					t.Fatal("lost preflight", job.Status, job.Next)
				}
				x := reopenPublication(t, e, f, f)
				if x.step(t.Context()) {
					t.Fatal("restarted too early")
				}
				x.db.Tasks[0].Next = time.Time{}
				if !x.step(t.Context()) || x.db.Tasks[0].Status != "pr_open" || len(f.requested) != 1 {
					t.Fatal("deferred dispatch")
				}
			case "transport":
				if job.Status != "queued" || job.Attempt != 1 || check.count.Load() != 1 || bytes.Contains(callSnapshot(t, e), []byte("private response")) {
					t.Fatal("unexpected retry", job.Status, job.Error)
				}
			default:
				if job.Status != "failed" || (!strings.Contains(job.Error, "Issue")) || mode != "label-changed" && check.count.Load() != 0 {
					t.Fatal("policy", job.Status, job.Error)
				}
			}
		})
	}
}

func TestIssueGuardRechecksResubmission(t *testing.T) {
	deny := func(int, *forge.Issue) error { return forge.ErrIssueChanged }
	t.Run("repair", func(t *testing.T) {
		e, f, job := queuedCorrection(t)
		paid := job.Cost
		check := &checkedIssues{Forge: f, before: deny}
		e.forge = check
		for i := range 2 {
			if i > 0 && e.Action(job.ID, "retry") != nil {
				t.Fatal("manual retry")
			}
			if !e.step(t.Context()) || job.Status != "failed" || len(f.publications) != 1 || len(f.requested) != 1 || job.Number != 9 || job.Cost != paid || int(check.count.Load()) != i+1 {
				t.Fatal(job.Status, job.Error)
			}
			noIssueWork(t, e, job)
		}
	})
	t.Run("review", func(t *testing.T) {
		e, repo, m := failedReview(t)
		enqueueReview(t, e)
		job := e.db.Tasks[0]
		paid := job.Cost
		check := &checkedIssues{Forge: repo, before: deny}
		e.forge = check
		calls := len(m.calls)
		if !e.step(t.Context()) || job.Status != "failed" || job.Cost != paid || len(m.calls) != calls || check.count.Load() != 1 || len(e.db.ReviewCandidates) != 0 || e.step(t.Context()) {
			t.Fatal(job.Status, job.Error)
		}
		noIssueWork(t, e, job)
	})
}

func TestIssueGuardUTF8AndPrivacy(t *testing.T) {
	e, f := liveHarness(t)
	e.db.Tasks = nil
	f.issueTitle = strings.Repeat("校验", 55)
	f.issueBody = strings.Repeat("文件", 1500)
	check := &checkedIssues{Forge: f}
	e.forge = check
	if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	job := e.db.Tasks[0]
	if !strings.HasSuffix(job.Title, "…") || !strings.HasSuffix(job.Description, "…") {
		t.Fatal("fixture was not clipped")
	}
	e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
	job.Files = []string{"src/private/hidden.go"}
	detail, err := e.TaskDetail(AdminEntry(), job.ID, "")
	if err != nil || bytes.Contains(detail.Body, []byte("issue_guard")) {
		t.Fatal("hidden issue notice", err)
	}
	job.Files = nil
	if !e.step(t.Context()) || job.Status != "pr_open" || check.count.Load() != 3 {
		t.Fatal(job.Status, job.Error)
	}
}

func TestIssueGuardLabelSettings(t *testing.T) {
	e, f := liveHarness(t)
	before := e.revision()
	if err := e.UpdateSettings(policyPatch(t, e, `{"issue_label":"fix,security"}`)); err == nil || !strings.Contains(err.Error(), "单个") || e.revision() != before {
		t.Fatal("accepted multiple labels or changed settings", err)
	}
	applyPolicy(t, e, `{"issue_label":"new authorization"}`)
	x := reopenPublication(t, e, f, f)
	if x.cfg.Label != "new authorization" {
		t.Fatal("label not saved")
	}
	// The deployed label is used when the task starts; the old scan does not
	// grant authority independently of this fresh GET.
	reader := &labelWitness{Forge: f}
	x.forge = reader
	if !x.step(t.Context()) || reader.seen != "new authorization" || len(f.requested) != 0 || x.db.Tasks[0].Status != "cancelled" {
		t.Fatal(reader.seen, x.db.Tasks[0].Status)
	}
}

type labelWitness struct {
	Forge
	seen string
}

func (f *labelWitness) CheckIssue(_ context.Context, _ string, label string, _ int) (forge.Issue, error) {
	f.seen = label
	return forge.Issue{}, forge.ErrIssueChanged
}
