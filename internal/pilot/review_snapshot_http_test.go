package pilot

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/testhttp"
)

func TestReviewRetrySnapshotHTTP(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  int
		reads int32
	}{
		{"ref", 429, 1},
		{"zipball", 403, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			e, repo, models := failedReview(t)
			task := e.db.Tasks[0]
			id, paid, spent := task.ID, task.Cost, e.db.Spent
			calls := digest(task.Calls)
			original := e.db.ReviewCandidates[id]
			quote := reviewQuote(t, e)
			enqueueReview(t, e)

			reset := now().Add(5 * time.Minute).Truncate(time.Second)
			var reads atomic.Int32
			server := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
				n := reads.Add(1)
				path := "/repos/demo/checkout/git/ref/heads/main"
				if n == 2 {
					path = "/repos/demo/checkout/zipball/" + reviewBase
				}
				if n > tc.reads || r.Method != "GET" || r.URL.Path != path {
					t.Error("unexpected GitHub request")
					w.WriteHeader(500)
					return
				}
				if n < tc.reads {
					fmt.Fprintf(w, `{"object":{"type":"commit","sha":%q}}`, reviewBase)
					return
				}
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
				w.WriteHeader(tc.code)
				fmt.Fprint(w, `{"message":"private-upstream-response"}`)
			})
			previous := http.DefaultTransport
			http.DefaultTransport = server.Client.Transport
			defer func() { http.DefaultTransport = previous }()
			client := func() *forge.Client {
				return &forge.Client{BaseURL: server.URL, Token: "private-github-token"}
			}
			e.forge = client()
			e.attachGitHubCooldown()
			if !e.step(ctx) || !githubRetryAt(e.githubLimit()).Equal(reset) {
				t.Fatal("missing rate-limited review dispatch")
			}

			checkUnpaid := func(x *Engine) {
				t.Helper()
				job := x.find(id)
				if reads.Load() != tc.reads || models.tests != 1 || len(models.calls) != 4 || len(repo.publications) != 0 ||
					job.Cost != paid || x.db.Spent != spent || digest(job.Calls) != calls || x.reserved != 0 || x.db.PRs != 0 ||
					len(x.active)+len(x.allowance.claims)+len(x.db.Inflight)+len(x.db.Pending)+len(x.db.Proofs) != 0 {
					t.Fatalf("unexpected work after HTTP %d: tests=%d calls=%d reads=%d", tc.code, models.tests, len(models.calls), reads.Load())
				}
				if raw := callSnapshot(t, x); bytes.Contains(raw, []byte("private-")) {
					t.Fatal("raw GitHub response or token entered the journal")
				}
				history := x.db.History[id]
				if len(history) != 2 || history[1].Status != "failed" || history[1].Attempt != original.SourceAttempt+1 ||
					int(history[1].ReviewSource) != original.SourceAttempt || history[1].Calls != 0 || history[1].Cost != 0 ||
					history[1].Failure != "重审前 GitHub 限流" {
					t.Fatal("missing history of the unpaid review attempt")
				}
			}
			checkFailed := func(x *Engine, stale string) string {
				t.Helper()
				checkUnpaid(x)
				job, candidate := x.find(id), x.db.ReviewCandidates[id]
				if job.Status != "failed" || job.Attempt != original.SourceAttempt || job.ReviewSource != 0 ||
					!job.Next.IsZero() || candidate.AuthorizedRevision != "" || !candidate.matches(job) || digest(candidate) != digest(original) {
					t.Fatalf("lost candidate or retained authorization: status=%s attempt=%d original=%d candidates=%d", job.Status, job.Attempt, original.SourceAttempt, len(x.db.ReviewCandidates))
				}
				q := reviewQuote(t, x)
				if q.Queued || q.WaitUntil != reset.Format(time.RFC3339) || q.Revision == "" || q.Revision == stale || q.EstimateUSD != quote.EstimateUSD ||
					q.SourceAttempt != original.SourceAttempt || x.RetryReview(AdminEntry(), id, ReviewRetryInput{stale, true}) == nil || x.step(ctx) {
					t.Fatal("review did not require a fresh confirmation")
				}
				return q.Revision
			}
			revision := checkFailed(e, quote.Revision)
			x := reopenPublication(t, e, client(), e.models)
			fresh := checkFailed(x, revision)
			if err := x.RetryReview(AdminEntry(), id, ReviewRetryInput{fresh, true}); err != nil {
				t.Fatal(err)
			}
			if q := reviewQuote(t, x); !githubRetryAt(x.githubLimit()).Equal(reset) || x.step(ctx) || !q.Queued || q.WaitUntil != reset.Format(time.RFC3339) ||
				x.find(id).Attempt != original.SourceAttempt || x.db.ReviewCandidates[id].Digest != original.Digest {
				t.Fatal("fresh authorization bypassed the restored cooldown")
			}
			checkUnpaid(x)
		})
	}
}
