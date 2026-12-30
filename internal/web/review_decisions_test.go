package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestReviewDecisionHTTP(t *testing.T) {
	const key, prompt, feedback = "private-model-key", "private-review-guidance", "private-review-comment"
	const price = .00012 // 100 input + 20 output tokens at $1 per million.
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint = "live", t.TempDir(), "https://model.invalid/private-model-path"
	cfg.Model, cfg.Reviewer, cfg.Approval, cfg.Retries = "writer", "critic", true, 0
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Workflow = &pilot.Workflow{PauseReviewFailure: true}
	cfg.Team = &pilot.AgentTeam{Reviewer: agent.Profile{Prompt: prompt, Fallback: &agent.Fallback{Model: "standby"}}}
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	// Exercise the real protocol decoder and accounting. Neither the model nor
	// the repository adapter can open an external connection.
	var requests atomic.Int32
	transport := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		requests.Add(1)
		var req struct{ Model string }
		if r.Method != "POST" || r.URL.String() != cfg.Endpoint+"/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil {
			return nil, fmt.Errorf("unexpected model request")
		}
		var answer string
		switch req.Model {
		case "writer":
			answer = `{"summary":"fix","edits":[{"path":"src/x","before":"old","after":"new"}]}`
		case "critic":
			answer = fmt.Sprintf(`{"approved":false,"feedback":%q}`, feedback)
		default:
			return nil, fmt.Errorf("unexpected fallback")
		}
		reply := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`, answer)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	gh := &planIndexForge{files: map[string]string{"src/x": "old"}}
	model := &agent.Client{APIKey: key, HTTPClient: &http.Client{Transport: transport}}
	tester := func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if files["src/x"] != "new" {
			return "", fmt.Errorf("missing generated change")
		}
		return "", nil
	}

	// Tighten the repository scope on restart, then restore it. Hidden reads
	// must not erase the verdict, generate extra calls or change the charge.
	var path, viewer, operator, outside string
	check := func(pass string) {
		t.Log("checking review decision", pass)
		hidden := pass == "restricted"
		cfg.Repos[0].ExcludePaths = nil
		if hidden {
			cfg.Repos[0].ExcludePaths = []string{"src/x"}
		}
		e, err := pilot.Open(cfg, gh, model, tester)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		h := Handler(e, fixtureRoot)
		if pass == "dispatch" {
			path = queueGateTask(t, h)
			mint := func(role, repo string) string {
				t.Helper()
				token, _, err := e.MintForRepos(role, role, 1, []string{repo})
				if err != nil {
					t.Fatal(err)
				}
				return token
			}
			viewer = mint("viewer", "demo/checkout")
			operator = mint("operator", "demo/checkout")
			outside = mint("operator", "demo/other")
			runReviewDecision(t, e, h, path)
		}
		id := strings.TrimPrefix(path, "tasks/")
		attempts := "attempts?id=" + id
		logs := "logs?kind=call&task=" + id + "&q=" + url.QueryEscape("审查要求修改")
		get := func(token, endpoint string, status int, dst any) {
			t.Helper()
			raw := accountHTTP(t, h, token, endpoint, "", status)
			for _, s := range []string{key, prompt, "private-model-path", fixtureRoot} {
				if strings.Contains(raw, s) {
					t.Fatal("exposed deployment data", endpoint)
				}
			}
			if (hidden || token == outside || endpoint != "v1/"+path) && strings.Contains(raw, feedback) {
				t.Fatal("exposed review feedback", endpoint)
			}
			if (hidden || token == outside || status != 200 || endpoint == "state?view=summary") && strings.Contains(raw, `"review_rejected"`) {
				t.Fatal("exposed review decision", endpoint)
			}
			if strings.Contains(raw, `"review_retry"`) {
				t.Fatal("explicit refusal offered as a temporary provider failure", endpoint)
			}
			if dst != nil && json.Unmarshal([]byte(raw), dst) != nil {
				t.Fatal("invalid response", endpoint)
			}
		}
		var task pilot.Task
		get(fixtureRoot, "v1/"+path, 200, nil)
		get(viewer, "v1/"+path, 200, &task)
		if task.ID != id || task.Status != "failed" || task.ApprovalID != "" || task.PR != "" ||
			task.Cost != 2*price || len(task.Calls) != 2 || requests.Load() != 2 || gh.snapshots != 1 {
			t.Fatal("refusal must fail the task without fallback, approval or publication")
		}
		writer, review := task.Calls[0], task.Calls[1]
		if writer.Status != "ok" || bool(writer.ReviewRejected) || review.Status != "ok" || review.Estimated ||
			review.Cost != price || review.Usage.Input != 100 || review.Usage.Output != 20 {
			t.Fatal("incorrect call outcome or usage")
		}
		if !hidden && (review.Stage != "review" || review.Model != "critic" || !bool(review.ReviewRejected) || !strings.Contains(task.Error, feedback)) {
			t.Fatal("task lost the review decision")
		}
		var report struct {
			Day   string
			Tasks []pilot.Task
			Spent float64 `json:"spent_usd"`
		}
		get(viewer, "state?view=report", 200, &report)
		var today float64
		for _, call := range task.Calls {
			if call.Time.UTC().Format(time.DateOnly) == report.Day {
				today += call.Cost
			}
		}
		if report.Day == "" || len(report.Tasks) != 1 || report.Spent != today || !slices.Equal(report.Tasks[0].Calls, task.Calls) {
			t.Fatal("report disagrees with task ledger")
		}
		var history struct{ Attempts []pilot.AttemptView }
		get(operator, attempts, 200, &history)
		var page struct {
			Total  int
			Events []struct {
				Task, Status, Message string
				Cost                  float64 `json:"cost_usd"`
				Rejected              bool    `json:"review_rejected"`
			}
		}
		get(operator, "v1/"+logs, 200, &page)
		if hidden {
			if len(history.Attempts) != 0 || len(page.Events) != 0 || page.Total != 0 || review.Stage != "" {
				t.Fatal("excluded path still searchable")
			}
		} else {
			if len(history.Attempts) != 1 || len(page.Events) != 1 || page.Total != 1 {
				t.Fatal("missing or duplicated decision")
			}
			a, row := history.Attempts[0], page.Events[0]
			if a.Status != "failed" || a.Review != "" || a.Cost != task.Cost || a.Calls != 2 || a.CallsIncomplete ||
				!slices.Equal(a.AgentCalls, task.Calls) || row.Task != id || row.Status != "ok" || !row.Rejected ||
				row.Cost != price || !strings.Contains(row.Message, "审查要求修改") {
				t.Fatal("attempt or call log disagrees with task ledger")
			}
		}
		var providers pilot.ProviderOverview
		get(fixtureRoot, "providers", 200, &providers)
		if len(providers.Providers) != 1 {
			t.Fatal("missing provider")
		}
		u := providers.Providers[0].Usage
		if u.Calls != 2 || u.Errors != 0 || u.Input != 200 || u.Output != 40 || u.Cost != task.Cost {
			t.Fatal("review counted as provider failure or excluded from spend")
		}
		m := scrape(t, h, fixtureRoot, 200)
		for name, want := range map[string]float64{
			`agent_calls{outcome="ok"}`: 2, `agent_calls{outcome="failed"}`: 0,
			"agent_call_failure_ratio": 0, "task_failure_ratio": 1, "reserved_usd": 0,
		} {
			if n, ok := m["forgepilot_"+name]; !ok || n != want {
				t.Fatal("incorrect metric", name, n)
			}
		}
		if report.Day == time.Now().UTC().Format(time.DateOnly) && m["forgepilot_daily_spent_usd"] != today {
			t.Fatal("metrics disagree with daily spend")
		}
		get(fixtureRoot, "state?view=summary", 200, nil)
		get(viewer, attempts, 403, nil)
		get(viewer, logs, 403, nil)
		get(operator, "providers", 403, nil)
		get(operator, "metrics", 403, nil)
		get(outside, path, 404, nil)
		get(outside, attempts, 403, nil)
		get(outside, logs, 200, &page)
		get(outside, "v1/state?view=report", 200, &report)
		if page.Total != 0 || len(page.Events) != 0 || len(report.Tasks) != 0 || report.Spent != 0 {
			t.Fatal("another repository exposed review activity")
		}
	}
	check("dispatch")
	check("restricted")
	check("reopened")
}

func runReviewDecision(t *testing.T, e *pilot.Engine, h http.Handler, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		_, changed := e.Changes()
		var task pilot.Task
		if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, path, "", 200)), &task) != nil {
			t.Fatal("invalid task")
		}
		if task.Status == "failed" {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("review did not fail the task", task.Status)
		}
	}
}
