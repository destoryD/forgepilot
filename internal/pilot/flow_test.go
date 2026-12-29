package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Only the repository and model provider are fixtures. The scheduler, model
// protocol, edit matching, test runner, policy checks and state store are real.
type flowRepository struct {
	Forge
	published []forge.Publication
}

func (f *flowRepository) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	return forge.Snapshot{
		SHA: strings.Repeat("a", 40),
		Files: map[string]string{
			"src/color.txt": "red\n",
			"check.sh":      `test "$(cat src/color.txt)" = blue`,
		},
	}, nil
}

func (f *flowRepository) PublishTracked(_ context.Context, p forge.Publication, _ forge.PublicationProof, _ func(forge.PublicationProof) error) (forge.Pull, error) {
	f.published = append(f.published, p)
	return forge.Pull{RepoID: 17, PRID: 123, Number: 7, HeadSHA: strings.Repeat("b", 40), URL: "https://example.invalid/demo/app/pull/7"}, nil
}

func TestLiveDockerFlow(t *testing.T) {
	image := os.Getenv("FORGEPILOT_TEST_IMAGE")
	if image == "" {
		t.Skip("set FORGEPILOT_TEST_IMAGE to a local Alpine image")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Content string }
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
			http.Error(w, "invalid request", 400)
			return
		}
		user := req.Messages[1].Content
		var content string
		switch calls.Add(1) {
		case 1, 2:
			if req.Model != "writer" || !strings.Contains(user, "src/color.txt") {
				t.Error("missing writer context")
			}
			// First supply syntactically valid edits that fail the actual test.
			color := "green"
			if calls.Load() == 2 {
				if !strings.Contains(user, "Docker test failed") {
					t.Error("missing prior failure feedback")
				}
				color = "blue"
			}
			content = fmt.Sprintf(`{"summary":"Update color","edits":[{"path":"src/color.txt","before":"red","after":%q}]}`, color)
		case 3:
			if req.Model != "reviewer" || !strings.Contains(user, `"after":"blue\n"`) {
				t.Error("missing independent review or wrong patch")
			}
			content = `{"approved":true,"feedback":"Expected color is now set."}`
		default:
			t.Error("unexpected model call")
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":12}}`, content)
	}))
	defer srv.Close()
	cfg := Defaults()
	cfg.Mode, cfg.Data = "live", t.TempDir()
	cfg.Endpoint, cfg.Model, cfg.Reviewer = srv.URL+"/v1", "writer", "reviewer"
	cfg.InputPrice, cfg.OutputPrice = 2, 10
	cfg.Repos = []Repo{{Name: "demo/app", Base: "main", Paths: []string{"src/"}, Image: image, Command: []string{"sh", "check.sh"}}}
	store := &flowRepository{}
	engine, err := Open(cfg, store, &agent.Client{BaseURL: cfg.Endpoint, Model: cfg.Model, ReviewModel: cfg.Reviewer}, agent.Test)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if err = engine.Create("demo/app", "Correct the color", "Set src/color.txt to blue"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	task := engine.db.Tasks[0]
	if !engine.step(ctx) || task.Status != "queued" || calls.Load() != 1 || len(store.published) != 0 {
		t.Fatalf("bad patch should stop at Docker: %+v", task)
	}
	task.Next = time.Time{} // Skip backoff without bypassing the retry state machine.
	if !engine.step(ctx) || task.Status != "pr_open" || calls.Load() != 3 || len(store.published) != 1 || task.Number != 7 || task.Cost <= 0 {
		t.Fatalf("expected one reviewed PR: %+v", task)
	}
	got := store.published[0]
	if got.Original["src/color.txt"] != "red\n" || got.Changes["src/color.txt"] != "blue\n" || got.Branch != task.Branch {
		t.Fatalf("wrong snapshot or branch: %+v", got)
	}
}
