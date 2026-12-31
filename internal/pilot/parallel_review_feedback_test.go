package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func TestParallelReviewFeedbackRuntime(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"model":"writer"},"reviewer":{"model":"critic"},"repair":{"enabled":true,"model":"repair"},
		"specialists":[{"name":"接口复核","stage":"review","enabled":true,"parallel":true,"model":"api"},
		{"name":"定位","stage":"plan","when":"repair","enabled":true,"model":"plan"}]}}`)
	const last = "必须处理末项_UNIQUE"
	const tail = "必须检查其他接口_LAST"
	first := strings.Repeat("边界检查。", 201) + last
	second := strings.Repeat("A", 4096-len(tail)) + tail
	var requests sync.Map
	transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var msg struct {
			Model    string
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			return nil, err
		}
		var input struct{ Feedback string }
		if err := json.Unmarshal([]byte(msg.Messages[1].Content), &input); err != nil {
			return nil, err
		}
		answer := `{"summary":"changed","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		if input.Feedback != "" {
			requests.Store(msg.Model, input.Feedback)
		}
		if msg.Model == "plan" {
			answer = `{"advice":"review both issues"}`
		}
		if msg.Model == "critic" || msg.Model == "api" {
			feedback := first
			if msg.Model == "api" {
				feedback = second
			}
			answer = `{"approved":false,"feedback":"` + feedback + `"}`
			if input.Feedback != "" {
				answer = `{"approved":true,"feedback":"ok"}`
			}
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 10}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: transport}}
	task := e.db.Tasks[0]
	if !e.step(t.Context()) || task.Status != "queued" || len(task.Calls) != 3 || len(f.publications) != 0 {
		t.Fatalf("first round %s %d", task.Status, len(task.Calls))
	}
	for _, call := range task.Calls[1:] {
		if !call.ReviewRejected {
			t.Fatal("missing rejection receipt")
		}
	}
	want := "审查: 审查要求修改: " + first + "\n接口复核: 审查要求修改: " + second
	if task.Feedback != want || len(task.Logs[len(task.Logs)-1].Message) > 1003 {
		t.Fatalf("stored %d of %d bytes, or exceeded log bound", len(task.Feedback), len(want))
	}
	x, forge := bootCallSnapshot(t, e, callSnapshot(t, e))
	x.models = e.models
	task = x.find(task.ID)
	task.Next = time.Time{}
	if !x.step(t.Context()) || task.Status != "pr_open" || len(forge.publications) != 1 || len(task.Calls) != 7 {
		t.Fatal("repair failed", task.Status, task.Error)
	}
	for _, key := range []string{"plan", "repair", "critic", "api"} {
		if actual, ok := requests.Load(key); !ok || actual != want {
			t.Errorf("model %s did not receive both complete objections", key)
		}
	}
	if task.Cost != x.db.Spent || x.reserved != 0 || len(x.db.Inflight) != 0 {
		t.Fatal("repair did not settle exactly once")
	}
}

func TestParallelReviewFeedbackLimits(t *testing.T) {
	const reviewers = `{"agents":{"repair":{"enabled":true,"context_kib":8},"specialists":[
		{"name":"QA","enabled":true,"stage":"review","parallel":true},
		{"name":"API","enabled":true,"stage":"review","parallel":true},
		{"name":"UX","enabled":true,"stage":"review","parallel":true}]}}`
	for _, mode := range []string{"overflow", "context", "escaped", "pr-overflow"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			job := e.db.Tasks[0]
			if mode == "pr-overflow" {
				if !e.step(t.Context()) || job.Status != "pr_open" {
					t.Fatal("missing PR")
				}
				f.status = taskSignal(job, "failed", "prior")
				if err := e.SyncPRs(t.Context(), job.ID); err != nil {
					t.Fatal(err)
				}
				job.Next = time.Time{}
			}
			applyPolicy(t, e, reviewers)
			message := strings.Repeat("Q", 4096)
			switch mode {
			case "context":
				message = strings.Repeat("界", 900)
			case "escaped":
				message = strings.Repeat("<", 500)
			case "pr-overflow":
				message = strings.Repeat("提", 1200)
			}
			f.reject = true
			e.models = changingRefusal{f, message}
			published, calls := len(f.publications), len(job.Calls)
			if !e.step(t.Context()) || len(job.Calls) != calls+5 || len(f.publications) != published {
				t.Fatal("review did not complete", job.Status, job.Error)
			}
			for _, rec := range job.Calls[calls+1:] {
				if !rec.ReviewRejected || rec.Cost <= 0 {
					t.Fatal("missing paid refusal")
				}
			}
			cost := job.Cost
			want := "16 KiB"
			if mode != "overflow" {
				if job.Status != "queued" || strings.Count(job.Feedback, message) != 4 {
					t.Fatal("truncated handoff", job.Status, len(job.Feedback))
				}
				if mode == "pr-overflow" {
					f.status = taskSignal(job, "failed", strings.Repeat("f", 3200))
				} else {
					want = "上下文限制"
				}
				job.Next = time.Time{}
				if !e.step(t.Context()) {
					t.Fatal("no local preflight")
				}
			}
			if job.Status != "failed" || !strings.Contains(job.Error, want) || strings.Contains(job.Error, message) ||
				job.Cost != cost || len(job.Calls) != calls+5 || e.reserved != 0 || len(e.db.Inflight) > 0 || e.step(t.Context()) || len(f.publications) != published {
				t.Fatal("expected explicit stop without another request", job.Status, job.Error, len(job.Calls))
			}
			x, recovery := bootCallSnapshot(t, e, callSnapshot(t, e))
			if got := x.find(job.ID); got.Status != "failed" || got.Cost != cost || x.step(t.Context()) {
				t.Fatal("lost terminal failure after restart")
			}
			if mode == "overflow" {
				return
			}
			if err := x.Action(job.ID, "retry"); err != nil {
				t.Fatal(err)
			}
			if mode == "pr-overflow" {
				recovery.status = taskSignal(x.find(job.ID), "failed", strings.Repeat("f", 3200))
			}
			if !x.step(t.Context()) || x.find(job.ID).Status != "failed" || x.find(job.ID).Cost != cost ||
				len(recovery.requested) != 0 || len(recovery.publications) != 0 {
				t.Fatal("an unchanged input limit allowed a paid repair")
			}
			// Correct the local limit and retry after a restart. A preflight
			// diagnostic must not overwrite the last paid review.
			applyPolicy(t, x, strings.Replace(reviewers, `"context_kib":8`, `"context_kib":64`, 1))
			job = x.find(job.ID)
			if mode == "pr-overflow" {
				recovery.status = taskSignal(job, "failed", "latest")
			}
			if err := x.Action(job.ID, "retry"); err != nil {
				t.Fatal(err)
			}
			if !x.step(t.Context()) || len(recovery.requested) != 1 {
				t.Fatal("no manual recovery", job.Status, job.Error)
			}
			got := recovery.requested[0].Feedback
			if strings.Count(got, message) != 4 || mode == "pr-overflow" && !strings.HasPrefix(got, "failed: latest\n") {
				t.Fatal("preflight displaced the last review", len(got))
			}
		})
	}
}

func TestParallelReviewFeedbackBeforeSnapshot(t *testing.T) {
	e, f := liveHarness(t)
	job := e.db.Tasks[0]
	job.Max = 4
	f.reject = true
	const tail = "final instruction"
	e.models = changingRefusal{f, strings.Repeat("复核", 600) + tail}
	if !e.step(t.Context()) || job.Status != "queued" || !strings.HasSuffix(job.Feedback, tail) {
		t.Fatal("review did not request a repair")
	}
	want := job.Feedback
	e.forge = unavailableRepairSnapshot{f}
	job.Next = time.Time{}
	if !e.step(t.Context()) || job.Status != "queued" || len(job.Calls) != 2 {
		t.Fatal("snapshot error did not requeue")
	}
	x, r := bootCallSnapshot(t, e, callSnapshot(t, e))
	job = x.find(job.ID)
	job.Next = time.Time{}
	if !x.step(t.Context()) || len(r.requested) != 1 || !strings.HasPrefix(r.requested[0].Feedback, want) {
		t.Fatal("snapshot error displaced the last review")
	}
}

type unavailableRepairSnapshot struct{ *recorder }

func (unavailableRepairSnapshot) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	return forge.Snapshot{}, errors.New("temporary repository error")
}

func TestParallelReviewFeedbackRetry(t *testing.T) {
	for _, mode := range []string{"manual", "remote", "narrower", "sensitive"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			job := e.db.Tasks[0]
			if mode == "remote" {
				if !e.step(t.Context()) || job.Status != "pr_open" {
					t.Fatal("missing PR")
				}
				f.status = taskSignal(job, "failed", "prior")
				if err := e.SyncPRs(t.Context(), job.ID); err != nil {
					t.Fatal(err)
				}
				job.Next = time.Time{}
			} else {
				job.Max = 1
			}
			f.reject = true
			const tail = "require a second assertion"
			message := strings.Repeat("复核", 600) + tail
			if mode == "sensitive" {
				message += " password: example-only"
			}
			e.models = changingRefusal{f, message}
			if !e.step(t.Context()) {
				t.Fatal("missing rejection")
			}
			x, r := bootCallSnapshot(t, e, callSnapshot(t, e))
			job = x.find(job.ID)
			if mode == "remote" {
				if job.Status != "queued" {
					t.Fatal("missing repair")
				}
				// The diagnostic is already a substring of the local verdict.
				r.status = taskSignal(job, "failed", "assertion")
				job.Next = time.Time{}
			} else {
				if job.Status != "failed" || strings.Contains(job.Error, tail) {
					t.Fatal("expected a bounded failure message")
				}
				if mode == "narrower" {
					x.cfg.Repos[0].ExcludePaths = []string{"src/private/"}
				}
				if err := x.Action(job.ID, "retry"); err != nil {
					t.Fatal(err)
				}
			}
			if !x.step(t.Context()) || len(r.requested) != 1 {
				t.Fatal("repair not executed", job.Status, job.Error)
			}
			got := r.requested[0].Feedback
			if mode == "sensitive" || mode == "narrower" {
				if strings.Contains(got, tail) || strings.Contains(got, "example-only") {
					t.Fatal("forwarded restricted feedback")
				}
			} else if !strings.Contains(got, message) || mode == "remote" && !strings.HasPrefix(got, "failed: assertion\n") {
				t.Fatal("missing latest signal or local reviewer feedback")
			}
		})
	}
}
