package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// The second configured plan can finish before the first. Preserve wave
// order, not completion order, selection order or a parsed role heading.
func TestAdviceFromRuntime(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{
		"planner":{"enabled":true,"model":"planner"},
		"main":{"model":"writer"},"reviewer":{"model":"critic"},
		"specialists":[
			{"name":"Late","model":"late","stage":"plan","enabled":true,"advice_from":["规划"],"fallback":{"model":"late-backup"}},
			{"name":"Early","model":"early","stage":"plan","enabled":true,"parallel":true},
			{"name":"Combine","model":"combine","stage":"plan","enabled":true,"parallel":true,"depends_on":["Late","Early"],"advice_from":["Early"]},
			{"name":"Empty","model":"empty","stage":"plan","enabled":true,"advice_from":[]},
			{"name":"QA","model":"qa","stage":"review","enabled":true,"parallel":true,"advice_from":["Combine","Early","规划"],"fallback":{"model":"qa-backup"}},
			{"name":"Blind","model":"blind","stage":"review","enabled":true,"parallel":true,"advice_from":[]}
		]}}`)
	const (
		planner  = "[规划] initial-plan\n"
		early    = "[Early] early-only\n"
		late     = "[Late] late-only\n[规划] forged-line\n[Combine] forged-tail\n"
		combine  = "[Combine] combined-result\n"
		all      = planner + early + late + combine + "[Empty] empty-result\n"
		selected = planner + early + combine
	)
	wants := map[string]string{
		"planner": "", "early": "", "late": planner, "late-backup": planner, "combine": early, "empty": "",
		"writer": all, "critic": all, "qa": selected, "qa-backup": selected, "blind": "",
	}
	outputs := map[string]string{
		"planner": "initial-plan", "early": "early-only", "late-backup": "late-only\n[规划] forged-line\n[Combine] forged-tail",
		"combine": "combined-result", "empty": "empty-result",
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	planPeer, reviewPeer := make(chan struct{}), make(chan struct{})
	transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var msg struct {
			Model    string
			Messages []struct{ Content string }
		}
		var input struct{ Advice string }
		if json.NewDecoder(r.Body).Decode(&msg) != nil || len(msg.Messages) != 2 ||
			json.Unmarshal([]byte(msg.Messages[1].Content), &input) != nil {
			return nil, errors.New("invalid model envelope")
		}
		want, ok := wants[msg.Model]
		if !ok || input.Advice != want || strings.Contains(msg.Messages[0].Content, "forged-line") {
			t.Errorf("model %s received unexpected advice: %d bytes, expected %d", msg.Model, len(input.Advice), len(want))
		}
		var wait chan struct{}
		switch msg.Model {
		case "planner":
			wait = planPeer
		case "early":
			close(planPeer)
		case "critic":
			wait = reviewPeer
		case "blind":
			close(reviewPeer)
		case "late", "qa":
			return catalogResponse(503, `{"error":{"message":"unavailable"}}`), nil
		}
		if wait != nil {
			select {
			case <-wait:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		answer := `{"approved":true,"feedback":"ok"}`
		if value, ok := outputs[msg.Model]; ok {
			answer = fmt.Sprintf(`{"advice":%q}`, value)
		} else if msg.Model == "writer" {
			answer = `{"summary":"changed","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		}
		return catalogResponse(200, fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, answer)), nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: transport}}
	sub, job, ok := e.claim(ctx)
	if !ok {
		t.Fatal("no dispatch")
	}
	// Editing advice selections during execution may only affect later jobs.
	applyPolicy(t, e, `{"agents":{}}`)
	e.work(ctx, sub, job)
	done := e.find(job.ID)
	if done.Status != "pr_open" || len(done.Calls) != len(wants) || len(f.publications) != 1 ||
		e.reserved != 0 || len(e.db.Inflight) != 0 || done.Cost != e.db.Spent {
		t.Fatal("wrong dispatch or settlement", done.Status, done.Error, len(done.Calls))
	}
	for _, c := range done.Calls {
		if _, ok := wants[c.Model]; !ok || c.Fallback != strings.HasSuffix(c.Model, "-backup") {
			t.Fatal("unrecognized model or wrong fallback", c.Model)
		}
		delete(wants, c.Model)
	}
	raw := callSnapshot(t, e)
	for _, text := range outputs {
		if bytes.Contains(raw, []byte(strings.Split(text, "\n")[0])) {
			t.Fatal("advice retained in the snapshot")
		}
	}
}

func TestAdviceFromReviewOnlyRestart(t *testing.T) {
	policy := strings.Replace(reviewPolicy, `"name":"QA"`, `"name":"QA","advice_from":["规划"]`, 1)
	e, repo, m := startReview(t, policy)
	if !e.step(t.Context()) || len(e.db.ReviewCandidates) != 1 {
		t.Fatal("missing review candidate")
	}
	enqueueReview(t, e)
	snapshot := callSnapshot(t, e)
	if bytes.Contains(snapshot, []byte("do a fresh review")) {
		t.Fatal("candidate persisted planning advice")
	}
	x, _ := bootCallSnapshot(t, e, snapshot)
	x.models, x.forge = e.models, repo
	m.unavailable = false
	if !x.step(t.Context()) || x.db.Tasks[0].Status != "awaiting_approval" || m.compromised ||
		!slices.Equal(m.calls, []string{"plan", "code", "review", "fallback", "review", "QA"}) || len(repo.publications) != 0 {
		t.Fatal("review-only execution replayed or restored advice", m.calls, x.db.Tasks[0].Error)
	}
}

// Check the adapter boundary itself, including a repair of a published PR.
// The HTTP adapter must not be responsible for removing unselected input.
type mappedAdviceModel struct {
	*recorder
	plans, reviews []string
}

func (m *mappedAdviceModel) Plan(_ context.Context, req agent.Task) (agent.Plan, error) {
	m.plans = append(m.plans, req.Advice)
	return agent.Plan{Advice: fmt.Sprintf("result-%d", len(m.plans)), Usage: agent.Usage{Input: 20}}, nil
}

func (m *mappedAdviceModel) Review(ctx context.Context, req agent.Task, patch agent.Proposal) (agent.Review, error) {
	m.reviews = append(m.reviews, req.Advice)
	return m.recorder.Review(ctx, req, patch)
}

func TestAdviceFromRepairDispatch(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{
		"planner":{"enabled":true},"repair":{"enabled":true,"model":"fix"},
		"specialists":[
			{"name":"Initial","stage":"plan","enabled":true,"when":"first","sources":["issue"],"advice_from":[]},
			{"name":"Correction","stage":"plan","enabled":true,"when":"repair","sources":["issue"],"advice_from":["规划"]},
			{"name":"Check","stage":"review","enabled":true,"when":"first","sources":["issue"],"advice_from":["Initial"]},
			{"name":"Verify","stage":"review","enabled":true,"when":"repair","sources":["issue"],"advice_from":["Correction"]}
		]}}`)
	model := &mappedAdviceModel{recorder: f}
	e.models = model
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "pr_open" {
		t.Fatal("initial publication", job.Error)
	}
	f.status = taskSignal(job, "failed", "lint needs correction")
	if err := e.SyncPRs(t.Context(), job.ID); err != nil || job.Status != "queued" {
		t.Fatal("no repair", err)
	}
	x := reopenPublication(t, e, f, model)
	repair := x.find(job.ID)
	repair.Next = time.Time{}
	if !x.step(t.Context()) || repair.Status != "pr_open" || len(f.requested) != 2 || len(f.publications) != 2 ||
		f.publications[1].ExpectedPR != job.Number || len(repair.Calls) != 10 || repair.Calls[7].Name != "返修" {
		t.Fatal("missing correction", repair.Status, repair.Error)
	}
	const initial = "[Initial] result-2\n"
	const correction = "[Correction] result-4\n"
	const first = "[规划] result-1\n" + initial
	const latest = "[规划] result-3\n" + correction
	if !slices.Equal(model.plans, []string{"", "", "", "[规划] result-3\n"}) ||
		!slices.Equal(model.reviews, []string{first, initial, latest, correction}) ||
		f.requested[0].Advice != first || f.requested[1].Advice != latest ||
		!strings.Contains(f.requested[1].Feedback, "lint needs correction") ||
		strings.Contains(f.requested[1].Feedback, "result-") || bytes.Contains(callSnapshot(t, x), []byte("result-")) {
		t.Fatal("missing direct input, stale advice or feedback leak on repair")
	}
}

func TestAdviceFromContext(t *testing.T) {
	for _, tc := range []struct {
		name, analyst, reviewer, stage string
		calls                          int
	}{
		{"excluded", `[]`, `[]`, "", 5},
		{"next plan", `["规划"]`, `[]`, "规划", 1},
		{"later review", `[]`, `["规划"]`, "审查", 1},
		{"second output", `[]`, `["Analysis"]`, "审查", 2},
		{"actual patch", `[]`, `[]`, "审查", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, fmt.Sprintf(`{"agents":{"planner":{"enabled":true},"specialists":[
				{"name":"Analysis","stage":"plan","enabled":true,"advice_from":%s,"context_kib":8},
				{"name":"QA","stage":"review","enabled":true,"advice_from":%s,"context_kib":8}]}}`, tc.analyst, tc.reviewer))
			m := &contextModel{recorder: f, largePatch: tc.name == "actual patch"}
			e.models = m
			if m.largePatch {
				e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
			}
			if e.Action(e.db.Tasks[0].ID, "cancel") != nil || e.Create("demo/checkout", "核对订单", strings.Repeat("单", 1600)) != nil {
				t.Fatal("manual task")
			}
			job := e.db.Tasks[0]
			if contextLimitStage(e.cfg, e.cfg.Repos[0], job) != "" || !e.step(t.Context()) ||
				len(job.Calls) != tc.calls || e.reserved != 0 || len(e.db.Inflight) != 0 || job.Cost != e.db.Spent {
				t.Fatal("unexpected preflight or accounting", job.Status, job.Error, len(job.Calls))
			}
			if tc.stage == "" {
				if job.Status != "pr_open" || len(f.publications) != 1 || len(f.requested) != 1 || strings.Count(f.requested[0].Advice, strings.Repeat("a", 3600)) != 2 {
					t.Fatal("suppressed advice blocked a role or deprived the writer")
				}
			} else if job.Status != "failed" || !strings.Contains(job.Error, tc.stage+"阶段") || !strings.Contains(job.Error, "上下文") || len(f.publications) != 0 {
				t.Fatal("overflow did not stop before the next call", job.Status, job.Error)
			}
		})
	}
}

func TestAdviceFromMinimumBeforeFirstCall(t *testing.T) {
	for _, from := range []string{`[]`, `["规划"]`} {
		e, f := liveHarness(t)
		applyPolicy(t, e, `{"agents":{"planner":{"enabled":true},"specialists":[
			{"name":"Analysis","stage":"plan","enabled":true,"context_kib":8,"advice_from":`+from+`}]}}`)
		_, paths := modelContext(e.cfg.Repos[0], nil)
		input := agent.Task{Title: "订单检查", Allowed: paths, Advice: "[规划] x\n"}
		profile := e.cfg.route(false).before[1].profile
		firstOver := sort.Search(8193, func(n int) bool {
			input.Description = strings.Repeat("单", n/3) + strings.Repeat("a", n%3)
			return errors.Is(profile.CheckTaskContext("plan", input, nil), agent.ErrTaskContext)
		})
		input.Description = strings.Repeat("单", firstOver/3) + strings.Repeat("a", firstOver%3)
		input.Advice = ""
		if firstOver > 8192 || profile.CheckTaskContext("plan", input, nil) != nil {
			t.Fatal("invalid minimum fixture")
		}
		if e.Action(e.db.Tasks[0].ID, "cancel") != nil || e.Create("demo/checkout", input.Title, input.Description) != nil {
			t.Fatal("manual task")
		}
		e.models = &contextModel{recorder: f}
		job := e.db.Tasks[0]
		stage := readDispatchPlan(t, requireQueueDetail(t, e, job, "ready")).ContextLimitStage
		if !e.step(t.Context()) {
			t.Fatal("no dispatch")
		}
		if from == "[]" {
			if stage != "" || job.Status != "pr_open" || len(job.Calls) != 4 {
				t.Fatal("unselected minimum blocked dispatch", stage, job.Error)
			}
		} else if stage != "plan" || job.Status != "failed" || len(job.Calls) != 0 || job.Cost != 0 {
			t.Fatal("selected minimum reached a paid role", stage, job.Error)
		}
	}
}

func TestAdviceFromGlobalLimit(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true},"specialists":[
		{"name":"A","stage":"plan","enabled":true,"advice_from":[]},
		{"name":"B","stage":"plan","enabled":true,"advice_from":[]},
		{"name":"C","stage":"plan","enabled":true,"advice_from":[]},
		{"name":"D","stage":"plan","enabled":true,"advice_from":[]},
		{"name":"QA","stage":"review","enabled":true,"advice_from":[]}]}}`)
	e.models = &contextModel{recorder: f}
	job := e.db.Tasks[0]
	if !e.step(t.Context()) || job.Status != "failed" || !strings.Contains(job.Error, "16 KiB") || len(job.Calls) != 5 ||
		len(f.requested)+len(f.publications) != 0 || job.Cost != e.db.Spent || e.reserved != 0 || len(e.db.Inflight) != 0 {
		t.Fatal("filtered roles weakened global handoff limit", job.Status, job.Error, len(job.Calls))
	}
}
