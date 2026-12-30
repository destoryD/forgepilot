package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/testhttp"
)

// Coordinate the two real workers at independent review, after their
// Docker tests. The losing task must survive restart without a fifth call.
func TestPublicationQuotaDocker(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if image == "" {
		t.Skip("set FORGEPILOT_TEST_IMAGE to a local Alpine image")
	}
	t.Setenv("FORGEPILOT_TEST_LOOPBACK", "1")
	if host := os.Getenv("DOCKER_HOST"); host != "" && !strings.HasPrefix(host, "unix:///") {
		t.Fatal("publication quota test requires a local Docker socket")
	}
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	verifyConcurrentPRQuota(t, image, nil)
}

func TestPublicationQuotaWorkers(t *testing.T) {
	var tests atomic.Int32
	verifyConcurrentPRQuota(t, "fixture", func(_ context.Context, image string, steps []string, files map[string]string) (string, error) {
		if files["src/color.txt"] != "blue\n" || image != "fixture" || strings.Join(steps, " ") != "sh check.sh" {
			t.Error("runner received the wrong patch or instructions")
		}
		tests.Add(1)
		return "ok", nil
	})
	if tests.Load() != 2 {
		t.Fatal("expected each patch tested once", tests.Load())
	}
}

func verifyConcurrentPRQuota(t *testing.T, image string, test Tester) {
	t.Helper()
	const budget = 90 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	var calls, reviews atomic.Int32
	atReview, release := make(chan struct{}), make(chan struct{})
	srv := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Content string }
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || calls.Add(1) > 4 {
			t.Error("unexpected model request")
			http.Error(w, "unexpected", 400)
			return
		}
		var answer string
		switch req.Model {
		case "writer":
			answer = `{"summary":"Blue","edits":[{"path":"src/color.txt","before":"red","after":"blue"}]}`
		case "reviewer":
			if !strings.Contains(req.Messages[1].Content, `"after":"blue\n"`) {
				t.Error("unexpected patch")
			}
			if reviews.Add(1) == 1 {
				close(atReview)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
			}
			answer = `{"approved":true,"feedback":"Verified"}`
		default:
			t.Error("wrong model")
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":12}}`, answer)
	})
	defer cancel()
	cfg := Defaults()
	cfg.Mode, cfg.Data, cfg.PRs, cfg.Retries = "live", t.TempDir(), 1, 0
	cfg.Endpoint, cfg.Model, cfg.Reviewer = srv.URL+"/v1", "writer", "reviewer"
	cfg.InputPrice, cfg.OutputPrice = 2, 10
	// Match the setup wizard's deployment profile, including one-vCPU hosts.
	cfg.Sandbox = &agent.Sandbox{CPU: 1}
	if test == nil {
		// The first review deliberately waits for the second Docker sandbox
		// to finish. Bound it by the test budget, not the mock HTTP client's
		// five-second timeout for ordinary exchanges.
		srv.Client.Timeout = budget
		test = cfg.Sandbox.Test
	}
	for _, repo := range []string{"demo/first", "demo/second"} {
		cfg.Repos = append(cfg.Repos, Repo{Name: repo, Base: "main", Paths: []string{"src/"}, Image: image, Command: []string{"sh", "check.sh"}})
	}
	ai := &agent.Client{BaseURL: cfg.Endpoint, Model: cfg.Model, ReviewModel: cfg.Reviewer, HTTPClient: srv.Client}
	store := &quotaRepository{}
	e, err := Open(cfg, store, ai, test)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			e.Close()
		}
	})
	for _, r := range cfg.Repos {
		if err = e.Create(r.Name, "Correct the color", "Set src/color.txt to blue"); err != nil {
			t.Fatal(err)
		}
	}
	slowCtx, slow, ok := e.claim(ctx)
	if !ok {
		t.Fatal("missing first claim")
	}
	done := make(chan struct{})
	go func() { defer close(done); e.work(ctx, slowCtx, slow) }()
	defer func() { cancel(); <-done }()
	select {
	case <-atReview:
	case <-done:
		t.Fatal("first worker stopped before independent review", e.find(slow.ID).Error)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !e.step(ctx) {
		t.Fatal("second worker was not dispatched")
	}
	close(release)
	<-done
	task := e.find(slow.ID)
	if task.Status != "awaiting_approval" || len(store.published) != 1 || store.published[0].Repo == slow.Repo || e.db.PRs != 1 ||
		calls.Load() != 4 || reviews.Load() != 2 || task.Cost <= 0 || task.Attempt != 1 || task.Max != 1 || task.ReservedPR {
		t.Fatalf("status %s, %d calls, %d publications: %s", task.Status, calls.Load(), len(store.published), task.Error)
	}
	patch := e.db.Pending[slow.ID]
	if patch.Changes["src/color.txt"] != "blue\n" || digest(patch) != task.JournalDigest {
		t.Fatal("change not preserved")
	}
	if err = e.Decide(slow.ID, task.ApprovalID, "approve", ""); err != nil || e.step(ctx) {
		t.Fatal("quota bypassed", err)
	}
	// Simulate a UTC rollover while the server is stopped.
	e.db.Day = "2000-01-01"
	if err = e.save(); err != nil {
		t.Fatal(err)
	}
	x := reopenPublication(t, e, store, ai)
	closed = true
	if !x.step(ctx) || x.find(slow.ID).Status != "pr_open" || x.db.PRs != 1 || len(store.published) != 2 ||
		digest(store.published[1]) != digest(patch) || x.find(slow.ID).Cost != task.Cost || calls.Load() != 4 || x.step(ctx) {
		t.Fatal("approved replay did not reuse the exact patch", x.find(slow.ID).Error)
	}
}

type quotaRepository struct{ flowRepository }

func (f *quotaRepository) PublishTracked(_ context.Context, p forge.Publication, _ forge.PublicationProof, _ func(forge.PublicationProof) error) (forge.Pull, error) {
	f.published = append(f.published, p)
	n := int64(len(f.published))
	return forge.Pull{RepoID: 17 + n, PRID: 123 + n, Number: 7, HeadSHA: strings.Repeat("b", 40), URL: "https://github.com/" + p.Repo + "/pull/7"}, nil
}
