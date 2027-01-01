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
	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

// A retry must fetch the same base again before it can retest the patch.
type sdkReviewForge struct {
	pilot.Forge
	snapshots int
}

func (f *sdkReviewForge) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	f.snapshots++
	return forge.Snapshot{SHA: strings.Repeat("b", 40), Files: map[string]string{"src/x": "old"}}, nil
}

func TestSDKReviewRetryHTTP(t *testing.T) {
	const key = "fixture-gateway-token"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Protocol = "live", t.TempDir(), agent.ProtocolAgentSDK
	cfg.Endpoint, cfg.Model, cfg.Reviewer = "https://gateway.invalid/v1", "writer", "critic"
	cfg.Approval, cfg.Retries, cfg.InputPrice, cfg.OutputPrice = false, 2, 1, 1
	for _, repo := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	// Use the real SDK adapter with an in-memory gateway. Stop the worker
	// between attempts so a quote or a replay cannot execute the patch.
	var calls []string
	tr := goalPlanTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var job struct{ Model string }
		if r.Method != "POST" || r.URL.String() != cfg.Endpoint+"/runs" || r.Header.Get("Authorization") != "Bearer "+key || json.NewDecoder(r.Body).Decode(&job) != nil {
			return nil, fmt.Errorf("unexpected gateway request")
		}
		calls = append(calls, job.Model)
		output := `{"approved":true,"feedback":"ok"}`
		if job.Model == "writer" {
			output = `{"summary":"change","edits":[{"path":"src/x","before":"old","after":"new"}]}`
		} else if len(calls) == 2 {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"status":"rejected"}`))}, nil
		}
		reply := fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":100,"output_tokens":20}}`, output)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	gh := &sdkReviewForge{}
	model := &agent.Client{APIKey: key, HTTPClient: &http.Client{Transport: tr}}
	tests := 0
	e, err := pilot.Open(cfg, gh, model, func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		tests++
		if files["src/x"] != "new" {
			return "", fmt.Errorf("wrong patch")
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	path := queueGateTask(t, h)
	grant := func(role, repo string) string {
		t.Helper()
		token, _, err := e.MintForRepos(role, role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	op, other := grant("operator", "demo/checkout"), grant("operator", "demo/other")
	viewer, approver := grant("viewer", "demo/checkout"), grant("approver", "demo/checkout")
	type detail struct {
		pilot.Task
		Quote    *pilot.ReviewRetryQuote `json:"review_retry"`
		Dispatch json.RawMessage         `json:"dispatch_plan"`
	}
	read := func(token string) detail {
		t.Helper()
		raw := accountHTTP(t, h, token, "v1/"+path, "", 200)
		for _, hidden := range []string{key, "gateway.invalid", "review_candidates", "authorized_revision"} {
			if strings.Contains(raw, hidden) {
				t.Fatal("private review information in task detail", hidden)
			}
		}
		var d detail
		if json.Unmarshal([]byte(raw), &d) != nil {
			t.Fatal("invalid task detail")
		}
		return d
	}

	runLessonTask(t, e, h, path, "failed")
	failed := read(fixtureRoot)
	if failed.Attempt != 1 || failed.Max <= 1 || failed.Cost != .00012 || len(failed.Calls) != 2 || failed.Calls[1].Cost != 0 ||
		failed.Calls[1].Estimated || failed.Calls[1].Status != "failed" || bool(failed.Calls[1].ReviewRejected) ||
		failed.Quote == nil || failed.Quote.SourceAttempt != 1 || failed.Quote.EstimateUSD <= 0 || failed.Quote.Revision == "" || failed.Dispatch != nil {
		t.Fatal("unbilled SDK rejection must offer the retained patch for manual review")
	}
	plan := failed.Quote.Plan
	if plan == nil || !plan.ReviewOnly || plan.Repair || plan.Approval != "required" || plan.Reserved != failed.Quote.EstimateUSD ||
		len(plan.Waves) != 1 || plan.Waves[0].Stage != "review" || len(plan.Waves[0].Roles) != 1 || plan.Waves[0].Roles[0].Model != "critic" {
		t.Fatal("administrator missing accurate review-only quote plan")
	}
	quote := read(op).Quote
	if quote == nil || quote.Plan != nil || quote.Revision == "" || quote.Revision == failed.Quote.Revision || quote.EstimateUSD != failed.Quote.EstimateUSD ||
		read(viewer).Quote != nil || read(approver).Quote != nil {
		t.Fatal("incorrect quote or plan visibility")
	}
	accountHTTP(t, h, other, path, "", 404)
	retry := path + "/review-retry"
	confirm := fmt.Sprintf(`{"revision":%q,"confirmed":true}`, quote.Revision)
	for _, token := range []string{viewer, approver, other} {
		accountHTTP(t, h, token, retry, confirm, 403)
	}
	accountHTTP(t, h, fixtureRoot, retry, confirm, 409)
	accountHTTP(t, h, op, "v1/"+retry, confirm, 200)
	accountHTTP(t, h, op, retry, confirm, 409)
	queued := read(fixtureRoot)
	if queued.Status != "queued" || queued.Quote == nil || !queued.Quote.Queued || queued.Quote.Plan != nil || queued.Quote.Revision != "" ||
		queued.Dispatch == nil || tests != 1 || gh.snapshots != 1 || !slices.Equal(calls, []string{"writer", "critic"}) {
		t.Fatal("confirmation should only enqueue one review")
	}
	if preview, err := json.Marshal(plan); err != nil || string(preview) != string(queued.Dispatch) || read(op).Dispatch != nil {
		t.Fatal("queued review must match the administrator's preview and retain the same visibility")
	}
	runLessonTask(t, e, h, path, "awaiting_approval")
	reviewed := read(fixtureRoot)
	if tests != 2 || gh.snapshots != 2 || !slices.Equal(calls, []string{"writer", "critic", "critic"}) || reviewed.ApprovalID == "" ||
		reviewed.PR != "" || reviewed.Quote != nil || reviewed.Cost != .00024 || reviewed.Attempt != 2 || reviewed.Diff != failed.Diff {
		t.Fatal("review must retest the same patch and await approval without re-billing the writer")
	}
}
