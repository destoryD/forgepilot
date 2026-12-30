package pilot

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Run only against an explicitly supplied local image. GitHub operations
// and all model HTTP requests terminate in memory, including the fallback.
func TestReviewRetryDocker(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if runtime.GOOS != "linux" || image == "" {
		t.Skip("set FORGEPILOT_TEST_IMAGE to a local Alpine image on Linux")
	}
	if host := os.Getenv("DOCKER_HOST"); host != "" && !strings.HasPrefix(host, "unix:///") {
		t.Fatal("review retry test requires a local Docker socket")
	}
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	cfg := Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://model.invalid/v1", "code"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Sandbox = &agent.Sandbox{CPU: 1}
	const repo = "demo/checkout"
	cfg.Repos = []Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: image,
		Command: []string{"sh", "-ec", `test "$(cat src/y)" = new && test ! -e /tmp/prior && touch /tmp/prior && echo reviewed-in-docker`}}}
	f := &reviewRepo{recorder: &recorder{}, sha: reviewBase, original: "old"}
	models := &reviewModels{unavailable: true}
	client := &agent.Client{APIKey: "offline-review-fixture", HTTPClient: &http.Client{Transport: models}}
	tests := 0
	run := func(ctx context.Context, img string, cmd []string, files map[string]string) (string, error) {
		tests++
		if tests > 2 || img != image || files["src/y"] != "new" {
			t.Fatal("unexpected test invocation or changed patch")
		}
		log, err := cfg.Sandbox.Test(ctx, img, cmd, files)
		if err != nil || !strings.Contains(log, "reviewed-in-docker") {
			t.Fatalf("Docker pass %d failed: %v, %s", tests, err, log)
		}
		return log, nil
	}
	open := func() *Engine {
		t.Helper()
		e, err := Open(cfg, f, client, run)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	defer func() { e.Close() }()
	restart := func() {
		t.Helper()
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		e = open()
	}
	applyPolicy(t, e, reviewPolicy)
	if err := e.Create(repo, "Update y", "Set src/y to new"); err != nil {
		t.Fatal(err)
	}
	task := e.db.Tasks[0]
	if !e.step(ctx) || task.Status != "failed" || tests != 1 || len(e.db.ReviewCandidates) != 1 ||
		len(e.db.Pending) != 0 || len(f.publications) != 0 || !slices.Equal(models.calls, []string{"plan", "code", "review", "fallback"}) {
		t.Fatalf("review failure did not retain the tested draft: %s %s %v", task.Status, task.Error, models.calls)
	}
	id, diff, stale := task.ID, task.Diff, reviewQuote(t, e)
	checkCallSpend(t, .0002, task.Cost)
	restart()
	if e.step(ctx) || e.RetryReview(AdminEntry(), id, ReviewRetryInput{stale.Revision, true}) == nil {
		t.Fatal("restart repeated work or accepted an expired quote")
	}
	checkCallSpend(t, .0002, e.find(id).Cost)
	// A claimed review may hit a GitHub limit before the first retest.
	// This must consume the grant while preserving the actual tested bytes.
	firstGrant := reviewQuote(t, e).Revision
	enqueueReview(t, e)
	e.forge = &limitedReviewRepo{reviewRepo: f, fail: true}
	if !e.step(ctx) || e.find(id).Status != "failed" || e.find(id).Attempt != 1 || tests != 1 || len(models.calls) != 4 ||
		e.db.ReviewCandidates[id].Changes["src/y"] != "new" || e.db.ReviewCandidates[id].AuthorizedRevision != "" ||
		reviewQuote(t, e).WaitUntil == "" || e.RetryReview(AdminEntry(), id, ReviewRetryInput{firstGrant, true}) == nil {
		t.Fatal("limited preflight spent a review or lost the tested candidate")
	}
	checkCallSpend(t, .0002, e.find(id).Cost)
	restart()
	if e.step(ctx) || tests != 1 || len(models.calls) != 4 || len(f.publications) != 0 {
		t.Fatal("restart reused a revoked review grant")
	}
	enqueueReview(t, e)
	restart()
	models.unavailable = false
	task = e.find(id)
	if !e.step(ctx) || task.Status != "awaiting_approval" || task.ApprovalID == "" || e.cfg.Approval ||
		task.Diff != diff || e.db.Pending[id].Changes["src/y"] != "new" || e.db.Pending[id].BaseSHA != reviewBase ||
		tests != 2 || models.compromised || !slices.Equal(models.calls, []string{"plan", "code", "review", "fallback", "review", "QA"}) {
		t.Fatalf("review retry did not retest the original patch independently: %s %s %v", task.Status, task.Error, models.calls)
	}
	checkCallSpend(t, .0004, task.Cost)
	checkCallSpend(t, 0, e.reserved)
	history := attemptList(t, e, id, 3)
	if history[0].ReviewSource != 1 || history[0].Calls != 2 || history[0].Review == "" || history[2].Status != "failed" ||
		history[1].Status != "failed" || history[1].Failure != "重审前 GitHub 限流" || history[1].Calls != 0 || history[1].Cost != 0 {
		t.Fatal("missing original or independent review attempt")
	}
	checkCallSpend(t, .0002, history[0].Cost, history[2].Cost)
	restart()
	if e.step(ctx) || e.find(id).Status != "awaiting_approval" || e.find(id).ApprovalID != task.ApprovalID ||
		len(f.publications) != 0 || tests != 2 || len(models.calls) != 6 || len(e.db.ReviewCandidates) != 0 {
		t.Fatal("unapproved patch escaped its manual gate")
	}
	checkCallSpend(t, .0004, e.find(id).Cost)
}
