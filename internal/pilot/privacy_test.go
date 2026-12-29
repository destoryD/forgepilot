package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func requirePrivate(t *testing.T, v any, fields ...string) {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range fields {
		if bytes.Contains(body, []byte(s)) {
			t.Fatalf("private field %q returned by %T", s, v)
		}
	}
}

func TestPrivacyGoalScopeAndApproval(t *testing.T) {
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	p := GoalRequest{Repo: "demo/checkout", Title: "parent-marker", Description: "description-marker", Steps: []GoalStep{
		{Title: "first-marker", Milestone: "phase-marker", Description: "step-marker"},
		{Title: "second-marker"}, {Title: "third-marker"}, {Title: "fourth-marker"},
	}}
	e.cfg.Approval = true
	if _, _, err := e.CreateGoal(p); err != nil {
		t.Fatal(err)
	}
	g := e.GoalBoard().Goals[0]
	first, second, third, fourth := e.find(g.Steps[0].ID), e.find(g.Steps[1].ID), e.find(g.Steps[2].ID), e.find(g.Steps[3].ID)
	if !e.step(t.Context()) || first.Status != "awaiting_approval" || len(first.Calls) == 0 || first.Diff == "" {
		t.Fatal("missing approval fixture")
	}
	first.Calls[0].Name = "worker-marker"
	first.Logs = append(first.Logs, Event{Time: now(), Message: "log-marker"})
	first.Labels = []string{"label-marker"}
	second.Files = []string{"src/old.go"}
	if err := e.Action(third.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := e.Action(fourth.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.defaults
	cfg.Approval = true
	cfg.Repos[0].Paths = []string{"src/y"}
	x, err := Open(cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	first = x.find(first.ID)
	if !taskPathsAllowed(cfg.Repos[0], first) || taskPathsAllowed(cfg.Repos[0], x.find(second.ID)) {
		t.Fatal("incorrect policy fixture")
	}
	if x.db.Paused {
		if err = x.Pause(false); err != nil {
			t.Fatal(err)
		}
	}
	original := digest(x.db)
	who := AccessEntry{Scope: "selected", Repositories: []string{first.Repo}, Role: "operator", ID: "fixture"}
	private := []string{"parent-marker", "description-marker", "first-marker", "second-marker", "third-marker", "fourth-marker", "phase-marker", "step-marker", "worker-marker", "log-marker", "label-marker", "src/old.go", "src/y"}
	for _, actor := range []AccessEntry{AdminEntry(), who} {
		board := x.GoalsFor(actor)
		requirePrivate(t, board, private...)
		if len(board.Goals) != 1 || !board.Goals[0].Disabled || board.Goals[0].Cost != first.Cost || len(board.Goals[0].Steps) != 4 {
			t.Fatal("lost goal progress")
		}
		for _, view := range []string{"full", "summary", "report"} {
			snap, err := x.StateView(actor, view, "")
			if err != nil {
				t.Fatal(err)
			}
			requirePrivate(t, json.RawMessage(snap.Body), private...)
			if view == "summary" {
				var summary summaryView
				if json.Unmarshal(snap.Body, &summary) != nil {
					t.Fatal("summary")
				}
				for _, s := range g.Steps {
					if _, found := summary.TaskEstimates[s.ID]; found {
						t.Fatal("hidden estimate")
					}
					for _, action := range summary.Actions[s.ID] {
						if slices.Contains([]string{"retry", "resume", "prioritize"}, action) {
							t.Fatal("hidden start action")
						}
					}
				}
			}
		}
		for _, s := range g.Steps {
			detail, err := x.TaskDetail(actor, s.ID, "")
			if err != nil || !bytes.Contains(detail.Body, []byte(hiddenTaskTitle)) {
				t.Fatal("unredacted goal member", err)
			}
			requirePrivate(t, json.RawMessage(detail.Body), private...)
		}
		detail, _ := x.TaskDetail(actor, first.ID, "")
		var task Task
		if json.Unmarshal(detail.Body, &task) != nil || task.Cost != first.Cost || len(task.Calls) != len(first.Calls) || task.Calls[0].Cost != first.Calls[0].Cost || task.Diff != "" {
			t.Fatal("invalid hidden task totals")
		}
		if readLogs(t, x, actor, LogQuery{Task: first.ID}).Total != 0 {
			t.Fatal("hidden calls were searchable")
		}
		for _, term := range private {
			if queryPage(t, x, actor, TaskQuery{Q: term}).Total != 0 {
				t.Fatal("task text inferred", term)
			}
		}
	}
	if h, ok := x.AttemptHistory(first.ID); !ok || len(h) > 0 {
		t.Fatal("exposed history")
	}
	if k, err := x.SearchKnowledge(first.Repo, "marker", "tasks", 1); err != nil || k.HistoryMatches != 0 {
		t.Fatal("exposed knowledge", err)
	}
	if err := x.Decide(first.ID, first.ApprovalID, "approve", ""); !errors.Is(err, errTaskPathScope) {
		t.Fatal("hidden approval accepted", err)
	}
	for id, action := range map[string]string{second.ID: "prioritize", third.ID: "resume", fourth.ID: "retry"} {
		if err := x.Action(id, action); !errors.Is(err, errTaskPathScope) {
			t.Fatal("hidden start accepted", action, err)
		}
	}
	if x.step(t.Context()) || len(f.requested) != 1 || len(f.publications) != 0 || digest(x.db) != original {
		t.Fatal("hidden goal mutated, ran or published")
	}
	x.cfg.Repos[0].Paths = []string{"src/"}
	x.invalidateView()
	if restored := x.GoalBoard().Goals[0]; restored.Title != p.Title || restored.Steps[0].Milestone != p.Steps[0].Milestone || first.Diff == "" {
		t.Fatal("redaction destroyed original")
	}
	if err := x.Decide(first.ID, first.ApprovalID, "approve", ""); err != nil {
		t.Fatal("original approval invalid after restore", err)
	}
	x.cfg.Repos[0].Paths = []string{"src/y"}
	if x.step(t.Context()) || len(f.publications) != 0 {
		t.Fatal("approval replay ran outside group scope")
	}
}

func TestPrivacySensitiveTextAcrossViewsAndSearch(t *testing.T) {
	e := offline(t)
	task := queryFixture(9, now())
	const sensitive = "token=fixture-marker"
	const sensitiveID = "fp1_fixturemarker-testvalue"
	ordinary := strings.Repeat("test output   kept\n", 40)
	task.Title, task.Description, task.Error, task.Feedback, task.Summary = sensitive, sensitive, sensitive, sensitive, sensitive
	task.Logs = []Event{{now(), ordinary}, {now(), ordinary + sensitive}}
	task.Labels = []string{sensitiveID, "allowed"}
	task.Calls = []CallRecord{
		{Time: now(), Name: sensitive, Stage: sensitive, Status: sensitive, Model: sensitiveID, Provider: sensitive, Cost: .52, Estimated: true, Usage: agent.Usage{Input: 120}},
		{Time: now(), Name: "规划", Stage: "plan", Model: "plain-model", Provider: "default", Status: "ok", Cost: .12},
	}
	task.Cost = .64
	e.db.Tasks = []*Task{task}
	e.db.History = map[string][]AttemptRecord{task.ID: {
		{Attempt: 1, Status: "failed", Summary: sensitive, Review: sensitive, Failure: sensitive, Files: []string{"checkout/order.go"}, Diff: "+ safe"},
		{Attempt: 2, Status: "failed", Files: []string{"checkout/order.go"}, Diff: "+ " + sensitive},
	}}
	original := digest(e.db)
	actor := AdminEntry()
	full, err := e.StateView(actor, "full", "")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.TaskDetail(actor, task.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err = json.Unmarshal(full.Body, &payload); err != nil || len(payload.Tasks) != 1 || !bytes.Equal(payload.Tasks[0], detail.Body) {
		t.Fatal("full/detail mismatch", err)
	}
	var projected Task
	if err = json.Unmarshal(detail.Body, &projected); err != nil || projected.Logs[0].Message != ordinary || projected.Logs[1].Message != privateText ||
		projected.Calls[0].Name != privateText || projected.Calls[0].Cost != .52 || !projected.Calls[0].Estimated ||
		projected.Calls[0].Usage.Input != 120 || projected.Calls[1] != task.Calls[1] || !slices.Equal(projected.Labels, []string{"allowed"}) {
		t.Fatal("safe event text or metrics changed", err)
	}
	history, ok := e.AttemptHistory(task.ID)
	if !ok || len(history) != 2 || !history[0].Hidden || history[0].Diff != "" || history[1].Diff != "+ safe" {
		t.Fatal("unsafe historical patch")
	}
	requirePrivate(t, history, "fixture-marker", "fixturemarker")
	for _, view := range []string{"full", "summary", "report"} {
		snapshot, err := e.StateView(actor, view, "")
		if err != nil {
			t.Fatal(err)
		}
		requirePrivate(t, json.RawMessage(snapshot.Body), "fixture-marker", "fixturemarker")
		if view == "report" && !bytes.Contains(snapshot.Body, []byte("plain-model")) {
			t.Fatal("lost safe model")
		}
	}
	info, err := e.SearchKnowledge(task.Repo, "fixture-marker", "tasks", 1)
	if err != nil || info.HistoryMatches != 0 {
		t.Fatal("searchable knowledge marker")
	}
	logs := readLogs(t, e, actor, LogQuery{})
	requirePrivate(t, logs, "fixture-marker", "fixturemarker")
	for _, term := range []string{"fixture-marker", "fixturemarker"} {
		if readLogs(t, e, actor, LogQuery{Q: term}).Total != 0 || queryPage(t, e, actor, TaskQuery{Q: term}).Total != 0 {
			t.Fatal("private terms affected search")
		}
	}
	if queryPage(t, e, actor, TaskQuery{Q: "allowed"}).Total != 1 || digest(e.db) != original {
		t.Fatal("safe search or stored task changed")
	}
	task.Logs[1].Message = "secret=alternate-fixture"
	cached, err := e.TaskDetail(actor, task.ID, detail.ETag)
	if err != nil || cached.Body != nil {
		t.Fatal("private text changed public detail validator", err)
	}
}

func TestPrivacyGoalExplicitExclusionAndUnrelatedTasks(t *testing.T) {
	e := offline(t)
	p := goalPlan()
	p.Steps[0].Description = "private/hidden.txt"
	e.cfg.Repos[0].ExcludePaths = []string{"private/"}
	if _, _, err := e.CreateGoal(p); !errors.Is(err, errTaskPathScope) || e.db.Today != 0 {
		t.Fatal("admitted explicitly excluded goal", err)
	}
	e.cfg.Repos[0].ExcludePaths = nil
	if _, _, err := e.CreateGoal(p); err != nil {
		t.Fatal(err)
	}
	e.cfg.Repos[0].ExcludePaths = []string{"private/"}
	if !e.GoalBoard().Goals[0].Disabled || e.step(t.Context()) {
		t.Fatal("named hidden path did not stop the group")
	}
	task := addManual(t, e, "independent")
	if !e.step(t.Context()) || task.Status != "pr_open" {
		t.Fatal("unrelated task blocked")
	}
}

func TestPrivacyPlanningCallSummaries(t *testing.T) {
	e, _ := liveHarness(t)
	call := CallRecord{Name: "规划", Stage: "goal", Provider: "default", Model: "fp1_planningmarker-demo", Status: "ok", Cost: .42, Attempt: 1, Time: now()}
	e.db.Plans = []planReceipt{{PlanRecord: PlanRecord{Repo: e.cfg.Repos[0].Name, Estimate: .5, Call: call}}}
	original := digest(e.db)
	history := e.PlanHistory()
	if len(history) != 1 || history[0].Call.Model != privateText || history[0].Call.Cost != call.Cost {
		t.Fatal("invalid history projection")
	}
	admin, err := e.StateView(AdminEntry(), "report", "")
	if err != nil || !bytes.Contains(admin.Body, []byte("planning_calls")) {
		t.Fatal("missing admin summary", err)
	}
	requirePrivate(t, json.RawMessage(admin.Body), "planningmarker")
	viewer := AccessEntry{ID: "delegate", Role: "viewer", Scope: "all"}
	public, err := e.StateView(viewer, "report", admin.ETag)
	if err != nil || public.Body == nil {
		t.Fatal("incorrect delegated report validator", err)
	}
	requirePrivate(t, json.RawMessage(public.Body), "planning_calls", "planningmarker")
	if digest(e.db) != original {
		t.Fatal("mutated planning receipt")
	}
}
