package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGoalContextRankUsesCurrentTaskFirst(t *testing.T) {
	task := Task{
		Title:    "checkout",
		Feedback: "refund",
		Paths:    []string{"src/target.go"},
		Allowed:  []string{"src/"},
		Files: map[string]string{
			"src/target.go": "x", "src/checkout.go": "x", "src/error.go": "refund",
			"src/a.go": "x", "src/b.go": "x", "src/y.go": "x", "src/z.go": "x", "other.go": "x",
		},
		DependencyPaths: []string{"other.go", "src/z.go", "src/b.go", "src/z.go"},
	}
	req, err := taskRequest(task)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"src/target.go", "src/checkout.go", "src/error.go", "src/z.go", "src/b.go", "src/a.go", "src/y.go", "other.go"}
	before := slices.Clone(task.DependencyPaths)
	for range 20 {
		names, _, _ := rankFiles(task, req)
		if !slices.Equal(names, want) || !slices.Equal(before, task.DependencyPaths) {
			t.Fatalf("unexpected order %q", names)
		}
	}
	task.DependencyPaths = nil
	names, _, _ := rankFiles(task, req)
	if !slices.Equal(names[3:7], []string{"src/a.go", "src/b.go", "src/y.go", "src/z.go"}) {
		t.Fatal("changed ordinary order")
	}
}

func TestGoalContextLimitAndVisibility(t *testing.T) {
	task := Task{Files: map[string]string{}, DependencyPaths: []string{"missing.go"}}
	for name, body := range map[string]string{
		".env.dev": "blocked", "src/credentials.json": "blocked", "m.pem": "blocked", "../escape": "blocked",
		".github/workflows/b.yml": "blocked", "binary": "x\x00", "invalid.go": "\xff",
	} {
		if ContextFileEligible(name, body) {
			t.Fatal("accepted", name)
		}
		task.Files[name] = body
		task.DependencyPaths = append(task.DependencyPaths, name)
	}
	for i := range 60 {
		task.Files[fmt.Sprintf("f%02d.go", i)] = "ordinary"
	}
	for i := range 9 {
		name := fmt.Sprintf("z%02d.go", i)
		body := "最新内容"
		if !ContextFileEligible(name, body) {
			t.Fatal("missing eligible file")
		}
		task.Files[name] = body
		task.DependencyPaths = append(task.DependencyPaths, name, name)
	}
	none := task
	none.DependencyPaths = nil
	before, err := codingInput(none, proposalBytes)
	if err != nil || before.goalContextFiles != 0 || len(before.Files) != 48 || before.Files["z00.go"] != "" {
		t.Fatal("bad baseline", err)
	}
	req, err := codingInput(task, proposalBytes)
	if err != nil || req.goalContextFiles != 8 || len(req.Files) != 48 {
		t.Fatal(req.goalContextFiles, len(req.Files), err)
	}
	for i := range 9 {
		name := fmt.Sprintf("z%02d.go", i)
		if (req.Files[name] != "") != (i < 8) {
			t.Fatal("limit changed", name)
		}
	}
	for name := range req.Files {
		if !ContextFileEligible(name, task.Files[name]) {
			t.Fatal("blocked path included", name)
		}
	}
	all, err := codingInput(Task{Files: map[string]string{"f": "ok"}, Paths: []string{"f"}, DependencyPaths: []string{"f", "f"}}, proposalBytes)
	if err != nil || all.goalContextFiles != 1 {
		t.Fatal("overlapping hint counted incorrectly")
	}
}

func TestGoalContextWireAndUsage(t *testing.T) {
	task := Task{
		Title: "checkout", Paths: []string{"src/target.go"}, Allowed: []string{"src/"},
		DependencyPaths: []string{"removed.go", "src/.env", "src/secret.pem", "src/z7.go"},
		Files:           map[string]string{"src/target.go": "before", "src/checkout.go": "relevant", "src/.env": "private-only", "src/secret.pem": "private-only"},
	}
	for i := 7; i >= 0; i-- {
		name := fmt.Sprintf("src/z%d.go", i)
		task.Files[name] = strings.Repeat("现行", 512)
		task.DependencyPaths = append(task.DependencyPaths, name)
	}
	for _, size := range []int{8, 48} {
		t.Run(fmt.Sprintf("%dKiB", size), func(t *testing.T) {
			var prompt, reply string
			var calls, included int
			status := 200
			mock := transport{func(w http.ResponseWriter, r *http.Request) {
				calls++
				var envelope struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil || len(envelope.Messages) != 2 || envelope.Messages[0].Content != prompt || envelope.Messages[1].Role != "user" {
					t.Fatal("altered envelope", err)
				}
				user := envelope.Messages[1].Content
				if len(user)+len(prompt) > size<<10 || strings.Contains(user, "removed.go") || strings.Contains(user, "private-only") || strings.Contains(user, "\ufffd") {
					t.Fatal("invalid prompt boundary")
				}
				var got request
				decoder := json.NewDecoder(strings.NewReader(user))
				decoder.DisallowUnknownFields()
				if err := decoder.Decode(&got); err != nil {
					t.Fatal(err)
				}
				if prompt == reviewPrompt {
					if len(got.Files) != 0 || len(got.Changes) != 1 || got.Changes[0].Path != "src/target.go" || strings.Contains(user, "src/z") {
						t.Fatal("review inherited goal excerpts")
					}
				} else {
					if got.Files["src/checkout.go"] != "relevant" || got.Files["src/target.go"] != "before" {
						t.Fatal("lost current task")
					}
					included = len(got.Files) - 2
					if included < 1 || size == 8 && included >= 8 || size == 48 && included != 8 {
						t.Fatal("unexpected packing", included)
					}
					for i := range included {
						name := fmt.Sprintf("src/z%d.go", 7-i)
						body := got.Files[name]
						if body == "" || !utf8.ValidString(body) || !strings.HasPrefix(task.Files[name], body) {
							t.Fatal("incorrect excerpt", name)
						}
					}
				}
				w.WriteHeader(status)
				if status != http.StatusOK {
					return
				}
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":15,"completion_tokens":5,"goal_context_files":99}}`, reply)
			}}
			c := Client{BaseURL: "https://model.invalid/v1", Model: "fixture", Options: Profile{ContextKiB: size}, HTTPClient: &http.Client{Transport: mock}}
			prompt, reply = planningPrompt, `{"advice":"Check checkout"}`
			plan, err := c.Plan(t.Context(), task)
			if err != nil || plan.Usage.GoalContextFiles != included {
				t.Fatal("plan", plan, err)
			}
			b, err := json.Marshal(plan.Usage)
			if err != nil || string(b) != `{"prompt_tokens":15,"completion_tokens":5}` {
				t.Fatal("usage metadata exposed", string(b))
			}
			prompt, reply = codingPrompt, `{"summary":"fix","edits":[{"path":"src/target.go","before":"before","after":"after"}]}`
			p, err := c.Propose(t.Context(), task)
			if err != nil || p.Usage.GoalContextFiles != included {
				t.Fatal("proposal", p, err)
			}
			prompt, reply = reviewPrompt, `{"approved":true,"feedback":"ok"}`
			verdict, err := c.Review(t.Context(), task, p)
			if err != nil || !verdict.Approved || verdict.Usage.GoalContextFiles != 0 {
				t.Fatal("review", verdict, err)
			}
			prompt, status = planningPrompt, 503
			plan, err = c.Plan(t.Context(), task)
			if !IsTransient(err) || plan.Usage.GoalContextFiles != included {
				t.Fatal("service failure", plan, err)
			}
			prompt, reply, status = codingPrompt, `{"edits":[]}`, 200
			p, err = c.Propose(t.Context(), task)
			if err == nil || p.Usage.GoalContextFiles != included {
				t.Fatal("invalid answer", p, err)
			}
			c.Model = ""
			plan, err = c.Plan(t.Context(), task)
			if err == nil || plan.Usage.GoalContextFiles != 0 || calls != 5 {
				t.Fatal("pre-request failure", plan, err, calls)
			}
		})
	}
}
