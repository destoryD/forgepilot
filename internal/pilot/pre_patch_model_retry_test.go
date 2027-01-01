package pilot

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"syscall"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestPrePatchModelRetry(t *testing.T) {
	for _, phase := range []string{"first", "repair"} {
		for _, stage := range []string{"plan", "code"} {
			for _, status := range []int{400, 401, 403, 429, 503} {
				t.Run(fmt.Sprintf("%s/%s/%d", phase, stage, status), func(t *testing.T) {
					checkPrePatchRetry(t, phase, stage, status)
				})
			}
		}
	}
	t.Run("first/code/dial", func(t *testing.T) {
		checkPrePatchRetry(t, "first", "code", 0)
	})
}

func checkPrePatchRetry(t *testing.T, phase, stage string, status int) {
	t.Helper()
	e, repo := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true,"model":"plan"},"main":{"model":"write"},
		"repair":{"enabled":true,"model":"repair"},"reviewer":{"model":"review"},
		"specialists":[{"enabled":true,"name":"First","stage":"review","when":"first","model":"qa-first"},
			{"enabled":true,"name":"Repair","stage":"review","when":"repair","model":"qa-repair"}]}}`)
	job := e.db.Tasks[0]
	feedback, writer := "", "write"
	if phase == "repair" {
		feedback, writer = "Keep the published API compatible.", "repair"
		job.Feedback = feedback
	}
	failed := []string{"plan"}
	if stage == "code" {
		failed = append(failed, writer)
	}
	// An exhausted attempt needs explicit permission. Otherwise the
	// existing task retry policy can schedule the next attempt.
	manual := status == 401 || status == 403
	if manual {
		job.Max = 1
	}
	var calls []string
	e.models = &agent.Client{APIKey: "test-only", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		calls = append(calls, body.Model)
		if len(calls) == len(failed) {
			if status == 0 {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
			}
			return catalogResponse(status, `{"error":{"message":"request refused"}}`), nil
		}
		reply := `{"approved":true,"feedback":"verified"}`
		switch body.Model {
		case "plan":
			reply = `{"advice":"test the API"}`
		case "write", "repair":
			reply = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		}
		return catalogResponse(200, fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, reply)), nil
	})}}
	if !e.step(t.Context()) || !slices.Equal(calls, failed) || len(job.Calls) != len(failed) ||
		job.Calls[len(failed)-1].Status != "failed" || len(repo.publications) != 0 || e.reserved != 0 {
		t.Fatal("unexpected failed attempt", job.Status, job.Error, calls)
	}
	cost := float64(len(failed)-1) * .0001
	checkCallSpend(t, cost, job.Cost, e.db.Spent)
	x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models = e.models
	retry := x.find(job.ID)
	if manual {
		if retry.Status != "failed" || x.step(t.Context()) {
			t.Fatal("unexpected automatic retry", retry.Status)
		}
		if err := x.Action(retry.ID, "retry"); err != nil {
			t.Fatal(err)
		}
	} else {
		if retry.Status != "queued" || retry.Next.IsZero() {
			t.Fatal("lost automatic retry", retry.Status)
		}
		retry.Next = time.Time{}
	}
	plan := readDispatchPlan(t, requireQueueDetail(t, x, retry, "ready"))
	if retry.Feedback != feedback || plan.Repair != (phase == "repair") {
		t.Fatalf("diagnostic changed retry: repair=%t feedback=%q", plan.Repair, retry.Feedback)
	}
	want := append(failed, "plan", writer, "review", "qa-"+phase)
	if !x.step(t.Context()) || retry.Status != "pr_open" || !slices.Equal(calls, want) ||
		len(xf.publications) != 1 || x.reserved != 0 || len(x.db.Inflight) != 0 {
		t.Fatal("retry used wrong writer or reviewers", retry.Status, retry.Error, calls)
	}
	checkCallSpend(t, cost+.0004, retry.Cost, x.db.Spent)
}
