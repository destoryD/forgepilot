package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func contextGoal(t *testing.T) (*Engine, *recorder, *Task, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	p := goalPlan()
	p.Steps = []GoalStep{{Title: "第一步"}, {Title: "检查商品", DependsOn: []int{1}}}
	if _, _, err := e.CreateGoal(p); err != nil {
		t.Fatal(err)
	}
	jobs := e.GoalBoard().Goals[0].Steps
	return e, f, e.find(jobs[0].ID), e.find(jobs[1].ID)
}

func getContext(t *testing.T, e *Engine, job *Task) (*GoalContextInfo, TaskView) {
	t.Helper()
	v, err := e.TaskDetail(AdminEntry(), job.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Context *GoalContextInfo `json:"goal_context"`
	}
	if json.Unmarshal(v.Body, &body) != nil {
		t.Fatal("invalid context view")
	}
	return body.Context, v
}

type contextSnapshot struct {
	*recorder
	files map[string]string
}

func (f *contextSnapshot) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	return forge.Snapshot{SHA: strings.Repeat("b", 40), Files: f.files}, nil
}

func TestGoalContextUsesNewSnapshotAfterDependencyMerge(t *testing.T) {
	ctx := t.Context()
	e, f, parent, child := contextGoal(t)
	if v, _ := getContext(t, e, child); v != nil {
		t.Fatal("not opt-in")
	}
	applyPolicy(t, e, `{"workflow":{"goal_context_files":1}}`)
	waiting, start := getContext(t, e, child)
	if waiting == nil || waiting.Dependencies != 1 || waiting.Completed != 0 || waiting.Candidates != 0 || waiting.Paths == nil {
		t.Fatal(waiting)
	}
	if !e.step(ctx) || parent.Status != "pr_open" || e.step(ctx) || len(f.requested) != 1 || len(f.requested[0].DependencyPaths) != 0 {
		t.Fatal("prior to merge")
	}
	if result, _ := e.TaskDetail(AdminEntry(), child.ID, start.ETag); len(result.Body) != 0 {
		t.Fatal("unmerged paths exposed")
	}
	f.status = taskSignal(parent, "merged", "")
	if err := e.SyncPRs(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Action(parent.ID, "archive"); err != nil {
		t.Fatal(err)
	}
	if before, _ := getContext(t, e, parent); before != nil {
		t.Fatal("no dependency")
	}
	ready, changed := getContext(t, e, child)
	if changed.ETag == start.ETag || ready == nil || ready.Completed != 1 || ready.Limit != 1 || !slices.Equal(ready.Paths, []string{"src/y"}) {
		t.Fatal(ready)
	}
	parent.Summary = "historical private summary"
	parent.Diff = "historical private source"
	parent.Feedback = "historical private feedback"
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	x, fx := bootCallSnapshot(t, e, callSnapshot(t, e))
	child = x.find(child.ID)
	v, _ := getContext(t, x, child)
	if v == nil || v.Candidates != 1 || v.Paths[0] != "src/y" {
		t.Fatal("restart", v)
	}
	applyPolicy(t, x, `{"agents":{"planner":{"enabled":true,"model":"plan","context_kib":8},"main":{"model":"code","context_kib":8,"fallback":{"model":"backup"}},"reviewer":{"model":"review"}},"require_approval":true}`)
	files := map[string]string{"src/y": "fresh checkout data"}
	for i := 0; i < 60; i++ {
		files[fmt.Sprintf("src/a%02d", i)] = strings.Repeat("x", 1024)
	}
	x.forge = &contextSnapshot{fx, files}
	var calls []string
	x.models = &agent.Client{APIKey: "local-placeholder", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var body struct {
			Model    string
			Messages []struct{ Content string }
		}
		if json.Unmarshal(raw, &body) != nil || len(body.Messages) < 2 {
			return nil, errors.New("request")
		}
		if bytes.Contains(raw, []byte("historical private")) || bytes.Contains(raw, []byte("goal_context")) || bytes.Contains(raw, []byte("DependencyPaths")) {
			t.Error("historical data or metadata entered model input")
		}
		var data struct {
			Files map[string]string `json:"file_excerpts"`
		}
		if json.Unmarshal([]byte(body.Messages[len(body.Messages)-1].Content), &data) != nil {
			return nil, errors.New("user input")
		}
		if body.Model != "review" && (data.Files["src/y"] != "fresh checkout data" || len(data.Files) >= 48) {
			t.Error("current file absent", body.Model, len(data.Files))
		}
		if body.Model == "review" && len(data.Files) != 0 {
			t.Error("independent review inherited context")
		}
		calls = append(calls, body.Model)
		code, content := 200, `{"approved":true,"feedback":"checked"}`
		switch body.Model {
		case "plan":
			content = `{"advice":"Inspect the current file."}`
		case "code":
			code = 503
		case "backup":
			content = `{"summary":"updated from current snapshot","edits":[{"path":"src/y","before":"fresh checkout data","after":"new"}]}`
		case "review":
		default:
			return nil, fmt.Errorf("unexpected model")
		}
		payload := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, content)
		if code != http.StatusOK {
			payload = `{"error":{"message":"rejected before generation"}}`
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}}
	sub, job, ok := x.claim(ctx)
	if !ok || !slices.Equal(job.goalPaths, []string{"src/y"}) {
		t.Fatal("wrong claim", job.goalPaths)
	}
	// A hot edit must apply to later jobs without rewriting an active dispatch.
	applyPolicy(t, x, `{"workflow":{"goal_context_files":0}}`)
	if preview, _ := getContext(t, x, child); preview != nil {
		t.Fatal("disabled preview")
	}
	x.work(ctx, sub, job)
	if child.Status != "awaiting_approval" || len(fx.publications) > 0 || !slices.Equal(calls, []string{"plan", "code", "backup", "review"}) || len(child.Calls) != 4 {
		t.Fatal(child.Status, child.Error, calls)
	}
	for i, c := range child.Calls {
		if (i < 3) != (c.GoalContextFiles == 1) || c.Usage.GoalContextFiles != 0 || c.Fallback != (i == 2) {
			t.Fatal(i, c)
		}
	}
	records := readLogs(t, x, AdminEntry(), LogQuery{Task: child.ID, Kind: "call", Q: "前置任务文件"})
	if len(records.Events) != 3 || records.Events[0].GoalContextFiles != 1 {
		t.Fatal(records)
	}
	snap := callSnapshot(t, x)
	y, _ := bootCallSnapshot(t, x, snap)
	if y.find(child.ID).Calls[2].GoalContextFiles != 1 || !strings.Contains(y.find(child.ID).Diff, "fresh checkout data") {
		t.Fatal("missing history")
	}
	y.cfg.Repos[0].ExcludePaths = []string{"src/y"}
	for _, mode := range []string{"full", "report", "summary"} {
		out, err := y.StateView(AdminEntry(), mode, "")
		if err != nil || bytes.Contains(out.Body, []byte("goal_context")) || bytes.Contains(out.Body, []byte("src/y")) {
			t.Fatal("hidden paths", mode, err)
		}
	}
	if _, detail := getContext(t, y, y.find(child.ID)); bytes.Contains(detail.Body, []byte("goal_context")) {
		t.Fatal("hidden count")
	}
	if logs := readLogs(t, y, AdminEntry(), LogQuery{Task: child.ID, Q: "前置任务文件"}); len(logs.Events) != 0 {
		t.Fatal("hidden logs")
	}
	if y.find(child.ID).Calls[0].GoalContextFiles == 0 {
		t.Fatal("redaction mutated record")
	}
}

func TestGoalContextRejectsAmbiguousSnapshots(t *testing.T) {
	e, f, parent, child := contextGoal(t)
	applyPolicy(t, e, `{"workflow":{"goal_context_files":3}}`)
	if !e.step(t.Context()) {
		t.Fatal("root execution")
	}
	f.status = taskSignal(parent, "merged", "")
	e.poll(t.Context())
	if !e.step(t.Context()) || child.Status != "pr_open" {
		t.Fatal("dependent execution")
	}
	child.Calls[0].GoalContextFiles = 1
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	raw := callSnapshot(t, e)
	for _, bad := range []string{"-1", "9", "null", "false", "1.0", `"2"`, "256"} {
		for _, target := range []string{"1", "3"} {
			b := bytes.Replace(raw, []byte(`"goal_context_files":`+target), []byte(`"goal_context_files":`+bad), 1)
			if bytes.Equal(b, raw) || CheckState("live", bytes.NewReader(b)) == nil {
				t.Fatal("bad limit or record accepted", bad, target)
			}
		}
	}
	for i, mutate := range []func(*State, *Task){
		func(s *State, _ *Task) { s.Schema = 8 },
		func(_ *State, j *Task) { j.Calls[0].Stage = "review" },
		func(_ *State, j *Task) { j.Calls[0].Status = "simulated" },
		func(s *State, _ *Task) {
			for _, task := range s.Tasks {
				if task.ID == parent.ID {
					task.Calls[0].GoalContextFiles = 1
				}
			}
		},
	} {
		s := readCallState(t, raw)
		for _, job := range s.Tasks {
			if job.ID == child.ID {
				mutate(&s, job)
			}
		}
		b, err := json.Marshal(s)
		if err != nil || CheckState("live", bytes.NewReader(b)) == nil {
			t.Fatalf("damaged row %d accepted", i)
		}
	}
	applyPolicy(t, e, `{"workflow":{"goal_context_files":0}}`)
	history := callSnapshot(t, e)
	damaged := bytes.Replace(history, []byte(`"goal_context_files":3`), []byte(`"goal_context_files":false`), 1)
	if bytes.Equal(history, damaged) || CheckState("live", bytes.NewReader(damaged)) == nil {
		t.Fatal("bad history")
	}
	version := e.Settings(false).Versions[0].ID
	if err := e.UpdateSettings(SettingsPatch{Revision: e.revision(), Rollback: version}); err != nil || e.cfg.Workflow.GoalContextFiles != 3 {
		t.Fatal("rollback", err)
	}
}

func TestGoalContextInterleavesOnlyVerifiedDirectParents(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"workflow":{"goal_context_files":3}}`)
	if _, _, err := e.CreateGoal(goalPlan()); err != nil {
		t.Fatal(err)
	}
	steps := e.GoalBoard().Goals[0].Steps
	target, a, b, next := e.find(steps[0].ID), e.find(steps[1].ID), e.find(steps[2].ID), e.find(steps[3].ID)
	scope := indexScope(e.cfg.Repos[0])
	merge := func(job *Task, n int, paths ...string) {
		job.Status, job.Number, job.PR, job.Head = "merged", n, fmt.Sprintf("https://github.com/%s/pull/%d", job.Repo, n), strings.Repeat("e", 40)
		job.PathInfo = taskPathInfo{Published: paths, Scope: scope}
		job.Files = []string{"src/other-proposal"}
		e.db.Bindings[job.ID] = PullIdentity{RepoID: 17, PRID: int64(100 + n)}
	}
	merge(a, 1, "src/r", "src/d", "src/c", "src/r")
	partial, _ := getContext(t, e, target)
	if partial == nil || partial.Completed != 1 || partial.Dependencies != 2 || partial.Candidates != 3 {
		t.Fatal(partial)
	}
	merge(b, 2, "src/d", "src/b", "src/e")
	view, paths := e.goalContextLocked(target)
	if view.Completed != 2 || view.Candidates != 5 || !slices.Equal(view.Paths, []string{"src/c", "src/b", "src/d"}) ||
		!slices.Equal(paths, []string{"src/c", "src/b", "src/d", "src/r", "src/e"}) {
		t.Fatal(view, paths)
	}
	job := Task{dispatch: &e.cfg, goalPaths: paths}
	got := job.currentGoalPaths(map[string]string{"src/b": "data", "src/d": "\x00", "src/r": "x", "src/e": "z"})
	if !slices.Equal(got, []string{"src/b", "src/r", "src/e"}) {
		t.Fatal("missing and binary paths must not consume slots", got)
	}
	if v, _ := getContext(t, e, next); v == nil || v.Completed != 0 || v.Candidates != 0 {
		t.Fatal("transitive paths", v)
	}
	merge(target, 3, "src/direct")
	if v, _ := getContext(t, e, next); v == nil || !slices.Equal(v.Paths, []string{"src/direct"}) {
		t.Fatal("unexpected transitive parents", v)
	}
	delete(e.db.Bindings, a.ID)
	b.PathInfo.Scope = strings.Repeat("f", 64)
	v, _ := getContext(t, e, target)
	if v == nil || v.Candidates != 0 || v.Completed != 2 {
		t.Fatal("unsupported legacy or previous grant", v)
	}
	b.PathInfo.Scope = scope
	e.db.RestoreReview = restoreMarker()
	if v, _ := getContext(t, e, target); v != nil {
		t.Fatal("restore quarantine")
	}
	e.db.RestoreReview = RestoreReview{}
	e.cfg.Repos[0].ExcludePaths = []string{"src/direct"}
	if v, _ := getContext(t, e, target); v != nil {
		t.Fatal("changed goal scope")
	}
}
