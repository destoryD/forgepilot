package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

type lessonModels struct{ writes, reviews int }

func (m *lessonModels) Propose(_ context.Context, _ agent.Task) (agent.Proposal, error) {
	m.writes++
	return agent.Proposal{Summary: "unpublished summary", Changes: map[string]string{"src/x": fmt.Sprintf("body-%d", m.writes)}, Usage: agent.Usage{Input: 100}}, nil
}

func (m *lessonModels) Review(_ context.Context, _ agent.Task, p agent.Proposal) (agent.Review, error) {
	m.reviews++
	return agent.Review{Approved: p.Changes["src/x"] == "body-2", Feedback: "unpublished reviewer note", Usage: agent.Usage{Output: 25}}, nil
}

func runLessonTask(t *testing.T, e *pilot.Engine, h http.Handler, path, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		_, changed := e.Changes()
		var task pilot.Task
		if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, "v1/"+path, "", 200)), &task) != nil {
			t.Fatal("invalid task response")
		}
		if task.Status == want {
			return
		}
		if task.Status == "failed" || task.Status == "pr_open" || task.Status == "awaiting_approval" {
			t.Fatal("unexpected result", task.Status)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("task timed out", task.Status)
		}
	}
}

func TestKnowledgeLessonsHTTP(t *testing.T) {
	for _, category := range []string{"测试失败", "审查未通过"} {
		t.Run(category, func(t *testing.T) {
			cfg := pilot.Defaults()
			cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/v1"
			cfg.Approval, cfg.Retries, cfg.InputPrice, cfg.OutputPrice = true, 0, 1, 1
			for _, name := range []string{"demo/checkout", "demo/other"} {
				cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
			}
			model := &lessonModels{}
			repo := &planIndexForge{files: map[string]string{"src/x": "original"}}
			tester := func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
				if files["src/x"] == "body-1" && category == "测试失败" {
					return "unpublished test output", agent.ErrTestFailed
				}
				if !strings.HasPrefix(files["src/x"], "body-") {
					return "", errors.New("missing patch")
				}
				return "", nil
			}
			const endpoint = "v1/knowledge?repo=demo%2Fcheckout&kind=lessons"
			var operator, viewer, outside, path string
			var firstResult string
			check := func(phase string) {
				t.Helper()
				cfg.Repos[0].ExcludePaths = nil
				if phase == "restricted" {
					cfg.Repos[0].ExcludePaths = []string{"src/x"}
				}
				e, err := pilot.Open(cfg, repo, model, tester)
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				h := Handler(e, fixtureRoot)
				if phase == "run" {
					mint := func(role, name string) string {
						t.Helper()
						token, _, err := e.MintForRepos(role, role, 1, []string{name})
						if err != nil {
							t.Fatal(err)
						}
						return token
					}
					operator = mint("operator", "demo/checkout")
					outside = mint("operator", "demo/other")
					viewer = mint("viewer", "demo/checkout")
					path = queueGateTask(t, h)
					runLessonTask(t, e, h, path, "failed")
					raw := accountHTTP(t, h, fixtureRoot, endpoint, "", 200)
					if !strings.Contains(raw, `"history_matches":0`) {
						t.Fatal("listed a failure with no later review")
					}
					accountHTTP(t, h, operator, "v1/"+path+"/retry", "{}", 200)
					runLessonTask(t, e, h, path, "awaiting_approval")
				}
				accountHTTP(t, h, viewer, endpoint, "", 403)
				accountHTTP(t, h, outside, endpoint, "", 403)
				accountHTTP(t, h, operator, endpoint+"&kind=tasks", "", 400)
				raw := accountHTTP(t, h, operator, endpoint+"&q="+url.QueryEscape(category), "", 200)
				if admin := accountHTTP(t, h, fixtureRoot, endpoint, "", 200); admin != raw {
					t.Fatal("inconsistent scoped results", phase)
				}
				for _, hidden := range []string{"unpublished", "body-1", "body-2", "original", `"diff"`, `"review"`, `"agent_calls"`, `"approval_id"`} {
					if strings.Contains(raw, hidden) {
						t.Fatal("knowledge response leaked detail", hidden)
					}
				}
				var result struct {
					Matches int `json:"history_matches"`
					History []struct {
						ID, Status string
						Lesson     struct {
							Category string
							Failed   int       `json:"failed_attempt"`
							Reviewed int       `json:"reviewed_attempt"`
							At       time.Time `json:"reviewed_at"`
						}
					}
				}
				if json.Unmarshal([]byte(raw), &result) != nil {
					t.Fatal("bad JSON")
				}
				if phase == "restricted" {
					if len(result.History) != 0 || result.Matches != 0 || strings.Contains(raw, "src/x") {
						t.Fatal("counted restricted history")
					}
					return
				}
				if len(result.History) != 1 || result.Matches != 1 {
					t.Fatal("missing previously failed task", phase, result.Matches)
				}
				row := result.History[0]
				if row.ID != strings.TrimPrefix(path, "tasks/") || row.Status != "awaiting_approval" || row.Lesson.Category != category || row.Lesson.Failed != 1 || row.Lesson.Reviewed != 2 || row.Lesson.At.IsZero() {
					t.Fatal("unverified recovery or outcome", row)
				}
				if phase == "run" {
					firstResult = raw
				} else if firstResult != raw {
					t.Fatal("history changed on restart")
				}
				if strings.Contains(accountHTTP(t, h, operator, "v1/knowledge?repo=demo%2Fcheckout&kind=tasks", "", 200), `"lesson"`) {
					t.Fatal("changed existing task search")
				}
			}
			check("run")
			check("reopened")
			check("restricted")
			if model.writes != 2 || repo.snapshots != 2 || category == "测试失败" && model.reviews != 1 || category == "审查未通过" && model.reviews != 2 {
				t.Fatal("reading lessons dispatched work", model.writes, model.reviews, repo.snapshots)
			}
		})
	}
}
