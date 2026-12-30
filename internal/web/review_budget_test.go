package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestReviewBudgetHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Reviewer = "live", t.TempDir(), "writer", "critic"
	cfg.Endpoint, cfg.InputPrice, cfg.OutputPrice, cfg.Budget = "https://model.invalid/private-url", 1, 1, .5
	cfg.Workflow = &pilot.Workflow{PauseReviewFailure: true}
	for _, repo := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	cfg.ModelRoutes = []pilot.ModelRoute{{Repo: "demo/checkout", MaxAttemptUSD: .72,
		Reviewer: &pilot.ModelTarget{Model: "private-route", InputPrice: 10, OutputPrice: 10}}}
	var requests []string
	mock := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var query struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&query) != nil {
			return nil, fmt.Errorf("unexpected model payload")
		}
		requests = append(requests, query.Model)
		if query.Model == "writer" {
			reply := `{"choices":[{"message":{"content":"{\"summary\":\"fix\",\"edits\":[{\"path\":\"src/x\",\"before\":\"old\",\"after\":\"new\"}]}"}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
		}
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	})
	model := &agent.Client{APIKey: "private-model-key", HTTPClient: &http.Client{Transport: mock}}
	forge := &planIndexForge{files: map[string]string{"src/x": "old"}}
	e, err := pilot.Open(cfg, forge, model, func(context.Context, string, []string, map[string]string) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	path := queueGateTask(t, h)
	runReviewDecision(t, e, h, path)
	mint := func(role, repo string) string {
		t.Helper()
		key, _, err := e.MintForRepos(role, role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	op, viewer, outside := mint("operator", "demo/checkout"), mint("viewer", "demo/checkout"), mint("operator", "demo/other")
	call := func(key, route, body string, status int) string {
		t.Helper()
		raw := accountHTTP(t, h, key, route, body, status)
		for _, hidden := range []string{"private-route", "private-url", "private-model-key", "authorized_revision", "review_candidates", "daily_usd"} {
			if strings.Contains(raw, hidden) {
				t.Fatal("private settings or draft exposed", hidden)
			}
		}
		return raw
	}
	quote := func(token string, blocked bool) pilot.ReviewRetryQuote {
		t.Helper()
		raw := call(token, "v1/"+path, "", 200)
		var row struct {
			Review pilot.ReviewRetryQuote `json:"review_retry"`
		}
		if json.Unmarshal([]byte(raw), &row) != nil || row.Review.EstimateUSD != .69728 || row.Review.Queued ||
			blocked != strings.Contains(row.Review.BlockedReason, "全局每日预算") ||
			blocked == strings.Contains(raw, `"revision"`) || !blocked && len(row.Review.Revision) != 64 {
			t.Fatal("incorrect review authorization state", row.Review)
		}
		return row.Review
	}
	setBudget := func(limit float64) {
		t.Helper()
		accountHTTP(t, h, fixtureRoot, "settings", fmt.Sprintf(`{"revision":%q,"values":{"daily_usd":%g}}`, e.Settings(true).Revision, limit), 200)
	}
	request := func(revision string) string { return fmt.Sprintf(`{"revision":%q,"confirmed":true}`, revision) }
	retry := path + "/review-retry"
	reason := quote(op, true).BlockedReason
	if quote(fixtureRoot, true).BlockedReason != reason || strings.Contains(call(viewer, path, "", 200), `"review_retry"`) {
		t.Fatal("budget reason or scope changed")
	}
	call(outside, path, "", 404)
	call(viewer, retry, request(""), 403)
	call(outside, retry, request(""), 403)
	setBudget(1)
	stale := quote(op, false).Revision
	setBudget(.5)
	for _, revision := range []string{"", stale, strings.Repeat("a", 64)} {
		if raw := call(op, "v1/"+retry, request(revision), 409); !strings.Contains(raw, reason) {
			t.Fatal("missing permanent budget reason")
		}
	}
	quote(op, true)
	// The first generation has already charged this day. An empty day's
	// exact ceiling is still a valid one-shot confirmation.
	setBudget(.69728)
	call(op, retry, request(quote(op, false).Revision), 200)
	_, audit := e.AccessList()
	accepted := 0
	for _, row := range audit {
		if row.Action == "tasks.review-retry" {
			accepted++
		}
	}
	if accepted != 1 || !slices.Equal(requests, []string{"writer", "critic"}) || forge.snapshots != 1 {
		t.Fatal("denial created an authorization or extra work", accepted, requests, forge.snapshots)
	}
}
