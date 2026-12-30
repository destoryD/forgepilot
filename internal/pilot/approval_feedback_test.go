package pilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"forgepilot/internal/agent"
)

func returnManualPatch(t *testing.T, feedback string) (*Engine, *Task, *recorder) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := e.Create("demo/checkout", "核对订单", "修订订单明细"); err != nil {
		t.Fatal(err)
	}
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "awaiting_approval" {
		t.Fatal("missing approval")
	}
	if err := e.Decide(job.ID, job.ApprovalID, "reject", feedback); err != nil || job.Feedback != feedback || job.Status != "failed" {
		t.Fatal("missing rejection", err)
	}
	return e, job, f
}

func TestApprovalFeedbackSurvivesRetry(t *testing.T) {
	for _, tc := range []struct{ name, fill, tail string }{
		{"Chinese", "验", "禁止改动对账"},
		{"emoji", "🟢", "🟡🔵"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feedback := strings.Repeat(tc.fill, 1000-utf8.RuneCountInString(tc.tail)) + tc.tail
			e, job, _ := returnManualPatch(t, feedback)
			if strings.Contains(job.Error, tc.tail) {
				t.Fatal("fixture did not exercise clipped failure summary")
			}
			if tc.name == "emoji" {
				// The bounded attempt history may be evicted independently.
				e.db.History = nil
				if err := e.save(); err != nil {
					t.Fatal(err)
				}
			}
			x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
			var received []string
			x.models = &agent.Client{HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var req struct{ Messages []struct{ Content string } }
				var data struct{ Feedback string }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &data) != nil {
					t.Fatal("invalid model envelope")
				}
				received = append(received, data.Feedback)
				content := `{"summary":"change y","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if len(received) == 2 {
					content = `{"approved":true,"feedback":"ok"}`
				}
				return catalogResponse(200, fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, content)), nil
			})}}
			if err := x.Action(job.ID, "retry"); err != nil {
				t.Fatal(err)
			}
			if !x.step(t.Context()) || len(received) != 2 || x.find(job.ID).Status != "awaiting_approval" || len(f.publications) != 0 {
				t.Fatal("retry did not return to approval", len(received), x.find(job.ID).Error)
			}
			for i, got := range received {
				if !strings.Contains(got, feedback) {
					t.Fatalf("request %d lost the end of the %d-byte decision", i+1, len(feedback))
				}
			}
			callSnapshot(t, x)
		})
	}
}

func TestApprovalFeedbackRetryGuards(t *testing.T) {
	const tail = "禁止改动对账"
	note := strings.Repeat("验", 900) + tail
	t.Run("ordinary failure", func(t *testing.T) {
		e, job, _ := returnManualPatch(t, note)
		job.fail("人工退回 · another cause")
		if err := e.Action(job.ID, "retry"); err != nil || job.Feedback != "人工退回 · another cause" {
			t.Fatal("stale feedback replaced an unrelated error", err)
		}
	})
	t.Run("same clipped prefix", func(t *testing.T) {
		e, f := liveHarness(t)
		f.reject = true
		job := e.db.Tasks[0]
		job.Max = 1
		if !e.step(t.Context()) || job.Status != "failed" {
			t.Fatal("missing failed attempt")
		}
		job.Feedback = note
		job.fail("人工退回 · " + strings.Repeat("验", 900) + "different")
		want := job.Error
		if err := e.Action(job.ID, "retry"); err != nil || job.Feedback != want {
			t.Fatal("ordinary failure confused with a decision", err)
		}
	})
	t.Run("narrowed scope", func(t *testing.T) {
		e, job, f := returnManualPatch(t, note)
		e.cfg.Repos[0].ExcludePaths = []string{"src/y"}
		if err := e.Action(job.ID, "retry"); !errors.Is(err, errTaskPathScope) || job.Status != "failed" {
			t.Fatal("restricted task retried", err)
		}
		e.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
		if err := e.Action(job.ID, "retry"); err != nil || !e.step(t.Context()) || len(f.requested) != 2 ||
			strings.Contains(f.requested[1].Feedback, tail) || !strings.Contains(f.requested[1].Feedback, "Repository policy changed") {
			t.Fatal("old feedback survived a path policy change", err)
		}
	})
	t.Run("private tail", func(t *testing.T) {
		e, job, f := returnManualPatch(t, note+" password: example-only")
		if err := e.Action(job.ID, "retry"); err != nil || !e.step(t.Context()) || len(f.requested) != 2 ||
			strings.Contains(f.requested[1].Feedback, "example-only") {
			t.Fatal("expanded sensitive content into a model request", err)
		}
	})
	t.Run("saved review", func(t *testing.T) {
		e, _, _ := startReview(t, reviewPolicy)
		job := e.db.Tasks[0]
		job.Feedback = note
		if !e.step(t.Context()) || len(e.db.ReviewCandidates) != 1 {
			t.Fatal("missing saved review")
		}
		if err := e.Action(job.ID, "retry"); err != nil || job.Feedback != note || len(e.db.ReviewCandidates) != 0 {
			t.Fatal("review outage became repair instructions", err)
		}
	})
}
