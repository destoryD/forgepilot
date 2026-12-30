package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

type stopAfterAdvice struct {
	*recorder
	stop              func()
	calls, finalBytes int
	interrupted       bool
}

func (m *stopAfterAdvice) Plan(ctx context.Context, _ agent.Task) (agent.Plan, error) {
	m.calls++
	plan := agent.Plan{Advice: strings.Repeat("a", 4096), Usage: agent.Usage{Input: 100}}
	if m.calls == 4 {
		plan.Advice = strings.Repeat("b", m.finalBytes)
		m.stop() // The last answer is available, before the final charge.
		if m.interrupted {
			return plan, ctx.Err()
		}
	}
	return plan, nil
}

func TestShutdownBeforeAdviceSettlement(t *testing.T) {
	const fit = 16384 - 3*4096 - len("[规划] \n[A] \n[B] \n[C] \n")
	for _, tc := range []struct {
		name            string
		finalBytes      int
		status, attempt string
	}{
		{"overflow", fit + 1, "failed", "failed"},
		{"exact", fit, "queued", "interrupted"},
		{"incomplete", fit + 1, "queued", "interrupted"},
		{"operator", fit + 1, "cancelled", "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"planner":{"enabled":true},"specialists":[
				{"name":"A","stage":"plan","enabled":true},
				{"name":"B","stage":"plan","enabled":true},
				{"name":"C","stage":"plan","enabled":true}]}}`)
			job := e.db.Tasks[0]
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.models = &stopAfterAdvice{recorder: f, finalBytes: tc.finalBytes, interrupted: tc.name == "incomplete", stop: func() {
				if tc.name == "operator" {
					if err := e.Action(job.ID, "cancel"); err != nil {
						t.Error(err)
					}
				}
				cancel()
			}}
			if !e.step(ctx) || ctx.Err() == nil || job.Attempt != 1 || job.Status != tc.status || attemptList(t, e, job.ID, 1)[0].Status != tc.attempt {
				t.Fatal("wrong shutdown outcome", job.Status, job.Error)
			}
			lastStatus := "ok"
			if tc.name == "incomplete" {
				lastStatus = "failed"
			}
			if len(job.Calls) != 4 || job.Calls[3].Status != lastStatus ||
				math.Abs(job.Cost-400.0/1e6) > 1e-12 || job.Cost != e.db.Spent || len(e.db.Inflight) != 0 || e.reserved != 0 ||
				len(f.requested) != 0 || len(f.publications) != 0 {
				t.Fatal("incomplete settlement or extra work", len(job.Calls), job.Cost)
			}
			if tc.name == "overflow" {
				x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
				if !strings.Contains(job.Error, "16 KiB") || x.step(t.Context()) || x.db.Spent != job.Cost {
					t.Fatal("restart lost the context stop or repeated paid work")
				}
			}
		})
	}
}

func TestAdviceEscapedMinimumBeforePaidPlan(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"context_kib":8},"specialists":[
		{"name":"研<&","stage":"plan","enabled":true}]}}`)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	_, paths := modelContext(e.cfg.Repos[0], nil)
	req := agent.Task{Title: "核对订单", Allowed: paths, Advice: "[研<&] z\n"}
	writer := e.cfg.route(false).writer.profile
	// Find the first byte that cannot fit with a real one-byte response.
	// The role name expands in JSON, so a raw-byte check is insufficient.
	description := func(n int) string {
		return strings.Repeat("单", n/3) + strings.Repeat("x", n%3)
	}
	firstOver := sort.Search(8193, func(n int) bool {
		req.Description = description(n)
		return errors.Is(writer.CheckTaskContext("code", req, nil), agent.ErrTaskContext)
	})
	if firstOver < 1 || firstOver > 8192 {
		t.Fatal("invalid writer context fixture")
	}
	req.Description = description(firstOver)
	req.Advice = "[研AB] z\n"
	if err := writer.CheckTaskContext("code", req, nil); err != nil {
		t.Fatal("expected the unescaped name to fit", err)
	}
	if err := e.Create("demo/checkout", req.Title, req.Description); err != nil {
		t.Fatal(err)
	}
	job := e.db.Tasks[0]
	shorter := *job
	shorter.Description = description(firstOver - 1)
	if stage := contextLimitStage(e.cfg, e.cfg.Repos[0], &shorter); stage != "" {
		t.Fatal("rejected an exact fit", stage)
	}
	if stage := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready")).ContextLimitStage; stage != "code" {
		t.Fatal("missed deterministic writer overflow", stage)
	}
	if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, "编码阶段") ||
		len(job.Calls) != 0 || e.db.Spent != 0 || e.reserved != 0 || len(e.db.Inflight) != 0 || len(f.publications) != 0 {
		t.Fatal("started a paid call despite impossible handoff", job.Status, job.Error, len(job.Calls))
	}
}

func TestGoalAdviceHandoff(t *testing.T) {
	const tail = "最后验收条件🚀"
	first := strings.Repeat("规", 1340)
	first += strings.Repeat("a", 4096-len(first)-len(tail)) + tail
	full := strings.Repeat("b", 4096)
	// Exactly 16 KiB including all role labels, separators and a minimal
	// last reply. Count in UTF-8 bytes, independently of the implementation.
	const labels = "[规划] \n[甲] \n[乙] \n[丙] \n[丁] \n"
	fourth := strings.Repeat("c", 16384-len(labels)-3*4096-1)
	for _, tc := range []struct {
		name      string
		replies   []string
		stopAfter int
	}{
		{"uneven", []string{first, "second", "third", "fourth", "last"}, 0},
		{"exact", []string{first, full, full, fourth, "z"}, 0},
		{"one-over", []string{first, full, full, fourth, "zz"}, 5},
		{"no-room-for-next-wave", []string{first, full, full, fourth + "c", "z"}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"require_approval":true,"agents":{
				"main":{"model":"writer"},"reviewer":{"model":"review"},
				"planner":{"enabled":true,"model":"p"},"specialists":[
					{"name":"甲","model":"a","stage":"plan","enabled":true,"parallel":true},
					{"name":"乙","model":"b","stage":"plan","enabled":true},
					{"name":"丙","model":"c","stage":"plan","enabled":true},
					{"name":"丁","model":"d","stage":"plan","enabled":true},
					{"name":"修订","model":"inactive","stage":"plan","enabled":true,"when":"repair"}]}}`)
			if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			id, _, err := e.CreateGoal(GoalRequest{Repo: "demo/checkout", Title: "多角色验证", Steps: []GoalStep{
				{Title: "修改订单"}, {Title: "后续任务", DependsOn: []int{1}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			job := e.goalTasks[(Goal{ID: id}).taskID(0)]
			inputs, outputs := map[string]string{}, map[string]string{}
			var combined string
			for i, model := range []string{"p", "a", "b", "c", "d"} {
				if i >= 2 { // The first two roles are peers.
					inputs[model] = combined
				}
				outputs[model] = fmt.Sprintf(`{"advice":%q}`, tc.replies[i])
				combined += "[" + []string{"规划", "甲", "乙", "丙", "丁"}[i] + "] " + tc.replies[i] + "\n"
			}
			inputs["writer"], inputs["review"] = combined, combined
			outputs["writer"] = `{"summary":"changed","edits":[{"path":"src/y","before":"old","after":"new"}]}`
			outputs["review"] = `{"approved":true,"feedback":"ok"}`
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			peer := make(chan struct{})
			transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var body struct {
					Model    string
					Messages []struct{ Content string }
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 || outputs[body.Model] == "" {
					return nil, errors.New("unexpected role or model request")
				}
				var req struct{ Advice string }
				if json.Unmarshal([]byte(body.Messages[1].Content), &req) != nil || req.Advice != inputs[body.Model] || strings.Contains(body.Messages[0].Content, tail) {
					t.Errorf("%s received incomplete or unexpected advice (%d bytes, expected %d)", body.Model, len(req.Advice), len(inputs[body.Model]))
				}
				switch body.Model {
				case "p":
					select {
					case <-peer:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				case "a":
					close(peer)
				}
				response := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, outputs[body.Model])
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
			})
			e.models = &agent.Client{BaseURL: e.cfg.Endpoint, HTTPClient: &http.Client{Transport: transport}}
			if !e.step(ctx) || job.Attempt != 1 || len(f.publications) != 0 || e.reserved != 0 || len(e.db.Inflight) != 0 {
				t.Fatal("invalid settlement", job.Status, len(job.Calls))
			}
			count := tc.stopAfter
			if count == 0 {
				count = 7
				if job.Status != "awaiting_approval" {
					t.Fatal("complete advice did not reach approval", job.Status, job.Error)
				}
			} else if job.Status != "failed" || !strings.Contains(job.Error, "16 KiB") || strings.Contains(job.Error, tail) {
				t.Fatal("missing permanent, private advice overflow", job.Status, job.Error)
			}
			if len(job.Calls) != count || math.Abs(job.Cost-float64(count)*110/1e6) > 1e-12 || job.Cost != e.db.Spent {
				t.Fatal("unexpected calls or charges", len(job.Calls), job.Cost)
			}
			for _, call := range job.Calls {
				if call.Status != "ok" || tc.stopAfter != 0 && call.Stage != "plan" {
					t.Fatal("settled role marked as failed or unexpected paid work", call.Stage, call.Status)
				}
			}
			x, xf := bootCallSnapshot(t, e, callSnapshot(t, e))
			if x.step(t.Context()) || len(xf.requested) != 0 || x.db.Spent != job.Cost || x.find(job.ID).Status != job.Status {
				t.Fatal("restart repeated work or lost the result")
			}
		})
	}
}
