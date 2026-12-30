package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func promptRequest(t *testing.T, e *Engine, raw string) PromptPreviewRequest {
	t.Helper()
	p := policyPatch(t, e, raw)
	return PromptPreviewRequest{Revision: p.Revision, Values: p.Values}
}

func TestPromptTemplateLimitsAndCredentials(t *testing.T) {
	e, _ := liveHarness(t)
	original := e.Settings(false).Revision
	bad := func(raw string) {
		t.Helper()
		p := policyPatch(t, e, raw)
		a := e.UpdateSettings(p)
		_, b := e.PreviewPrompts(PromptPreviewRequest{Revision: p.Revision, Values: p.Values})
		if a == nil || b == nil || e.Settings(false).Revision != original || strings.Contains(a.Error(), "private-value") || strings.Contains(b.Error(), "private-value") {
			t.Fatalf("invalid policy accepted or disclosed: %v %v", a, b)
		}
	}
	for _, item := range []string{
		`{}`, `null`, `{"id":"A","name":"T","body":"text"}`, `{"id":"aB","name":"T","body":"text"}`,
		`{"id":"9","name":"T","body":"text"}`, `{"id":"a b","name":"T","body":"text"}`,
		`{"id":"` + strings.Repeat("x", 41) + `","name":"T","body":"ok"}`,
		`{"id":"x","name":"bad ","body":"ok"}`, `{"id":"x","name":"bad\tname","body":"text"}`,
		`{"id":"x","name":"` + strings.Repeat("模", 27) + `","body":"ok"}`,
		`{"id":"x","name":"ok","body":"a\u0000b"}`, `{"id":"x","name":"ok","body":"  \n\t"}`,
		`{"id":"x","name":"ok","body":"` + strings.Repeat("x", 4001) + `"}`,
		`{"id":"x","name":"ok","description":"` + strings.Repeat("描", 107) + `","body":"ok"}`,
		`{"id":"x","name":"ok","body":"A"},{"id":"x","name":"B","body":"B"}`,
		`{"id":"x","name":"ok","body":"ok","unknown":true}`, `{"id":"x","name":"ok","Body":"ok"}`,
		`{"id":"x","name":"ok","body":"ok","body":"second"}`,
		`{"id":"x","name":"ok","body":"api_key=private-value"}`,
		`{"id":"x","name":"password:private-value","body":"ok"}`,
		`{"id":"x","name":"ok","body":"ok","description":"Bearer private-value"}`,
		`{"id":"sk-private-value","name":"ok","body":"ok"}`,
	} {
		bad(`{"prompt_templates":[` + item + `]}`)
	}
	for _, raw := range []string{
		`{"prompt_templates":null}`, `{"prompt_templates":{}}`,
		`{"agents":{"main":{"prompt_template":null}}}`,
		`{"agents":{"reviewer":{"prompt":"token=private-value"}}}`,
		`{"agents":{"specialists":[{"name":"private","stage":"plan","prompt":"ghp_private-value-123"}]}}`,
		`{"prompt_templates":[{"id":"x","name":"X","body":"password:"}],"agents":{"planner":{"prompt_template":"x","prompt":"private-value"}}}`,
	} {
		bad(raw)
	}
	templates := make([]PromptTemplate, 24)
	for i := range templates {
		templates[i] = PromptTemplate{ID: agent.PromptTemplateID(fmt.Sprintf("tag_%02d-", i) + strings.Repeat("x", 33)), Name: strings.Repeat("t", 80), Description: strings.Repeat("d", 320), Body: strings.Repeat("好", 512)}
	}
	encode := func(a []PromptTemplate) string {
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return `{"prompt_templates":` + string(raw) + `}`
	}
	bad(encode(append(slices.Clone(templates), PromptTemplate{ID: "extra", Name: "X", Body: "X"})))
	for i := range templates {
		templates[i].Body = "a"
	}
	bad(encode(append(slices.Clone(templates), PromptTemplate{ID: "extra", Name: "X", Body: "X"})))
	for i := range templates {
		templates[i].Body = strings.Repeat("好", 512)
	}
	templates[0].Body += "A"
	bad(encode(templates))
	templates[0].Body = strings.TrimSuffix(templates[0].Body, "A")
	applyPolicy(t, e, encode(templates))
	if len(e.cfg.PromptTemplates) != 24 {
		t.Fatal("valid limits rejected")
	}
}

func TestPromptTemplateDisabledRolesAndCombinedBytes(t *testing.T) {
	e, _ := liveHarness(t)
	const list = `"prompt_templates":[{"id":"guidance","name":"标题","description":"A\rB","body":"`
	body := strings.Repeat("节", 1333) + "!"
	local := strings.Repeat("a", 1998)
	request := func(role string) string { return "{" + list + body + `"}],"agents":{` + role + `}}` }
	for _, id := range []string{"main", "reviewer", "planner", "repair", "specialists"} {
		role := func(prompt, ref string) string {
			fields := fmt.Sprintf(`"prompt":%q,"prompt_template":%q`, prompt, ref)
			if id == "specialists" {
				return `"specialists":[{"enabled":false,"name":"custom","stage":"plan",` + fields + ` }]`
			}
			return fmt.Sprintf(`%q:{%s}`, id, fields)
		}
		for _, raw := range []string{request(role(local+"a", "guidance")), request(role("", "dangling"))} {
			if e.UpdateSettings(policyPatch(t, e, raw)) == nil {
				t.Fatal("invalid role accepted", id)
			}
		}
		applyPolicy(t, e, request(role(local, "guidance")))
		old := e.Settings(false).Revision
		if err := e.UpdateSettings(policyPatch(t, e, `{"prompt_templates":[]}`)); err == nil || e.Settings(false).Revision != old {
			t.Fatal("removed referenced template", id)
		}
		forecast, err := e.PreviewPrompts(promptRequest(t, e, "{}"))
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, item := range forecast.Roles {
			if item.Template == "guidance" {
				if item.Bytes != 6000 || item.Prompt != body+"\n\n"+local || (item.Enabled != (id == "main" || id == "reviewer")) {
					t.Fatal("wrong text or enabled state", id)
				}
				found++
			}
		}
		if found != 1 {
			t.Fatal("role not previewed", id)
		}
	}
	applyPolicy(t, e, request(`"main":{"prompt_template":"guidance","prompt":"`+local+`"}`))
	if _, err := e.PreviewWorkflow(workflowInput(t, e, "bugfix", "{}")); err == nil {
		t.Fatal("recipe exceeded composed prompt length")
	}
	applyPolicy(t, e, `{"agents":{"main":{"prompt_template":"guidance","prompt":"base"}}}`)
	plan, err := e.PreviewWorkflow(workflowInput(t, e, "bugfix", "{}"))
	if err != nil || plan.Agents.Main.PromptTemplate != "guidance" || strings.Contains(plan.Agents.Main.Prompt, body) || !strings.Contains(plan.Agents.Main.Prompt, "[ForgePilot/bugfix/writer]") {
		t.Fatal("workflow baked in a template", err)
	}
}

func TestPromptTemplateDeploymentPersistenceAndRollback(t *testing.T) {
	raw := `{"prompt_templates":[{"id":"base","name":"Base","body":"deployment"}],"agents":{"planner":{"prompt_template":"base"}}}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	open := func() *Engine {
		x, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { x.Close() })
		return x
	}
	e := open()
	initial := e.Settings(true).Revision
	stale := promptRequest(t, e, "{}")
	applyPolicy(t, e, `{"prompt_templates":[{"id":"base","name":"Changed","body":"override"}]}`)
	edit := e.Settings(true).Revision
	if _, err := e.PreviewPrompts(stale); err == nil || e.defaults.PromptTemplates[0].Body != "deployment" {
		t.Fatal("stale preview accepted or shared default slice")
	}
	applyPolicy(t, e, `{"prompt_templates":[],"agents":{}}`)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := open()
	if len(x.cfg.PromptTemplates) != 0 || x.cfg.team().Planner.PromptTemplate != "" {
		t.Fatal("deleted template revived")
	}
	v, err := x.PreviewVersion(edit)
	if err != nil || !bytes.Contains(v.Changes["prompt_templates"], []byte("override")) {
		t.Fatal("lost revision", err)
	}
	for i, id := range []string{edit, initial} {
		if err := x.UpdateSettings(SettingsPatch{Revision: x.Settings(true).Revision, Rollback: id}); err != nil {
			t.Fatal(err)
		}
		p, err := x.PreviewPrompts(promptRequest(t, x, "{}"))
		if err != nil || p.Roles[2].Prompt != []string{"override", "deployment"}[i] || p.Roles[2].Template != "base" || p.Roles[2].Enabled {
			t.Fatal("rollback lost disabled role", err)
		}
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	y := open()
	if y.cfg.PromptTemplates[0].Body != "deployment" || y.cfg.team().Planner.PromptTemplate != "base" {
		t.Fatal("could not reload restored data")
	}
}

func TestPromptTemplateLiveDispatchIsolation(t *testing.T) {
	e, f := liveHarness(t)
	const literal = "literal guidance {{.Repo}} $(echo test) — 不执行"
	const replacement = "new guidance"
	templates := func(body string) string {
		return fmt.Sprintf(`[{"id":"team-rules","name":"metadata-only","description":"private note","body":%q}]`, body)
	}
	applyPolicy(t, e, `{"prompt_templates":`+templates(literal)+`,
 "agents":{
 "main":{"prompt_template":"team-rules","prompt":"writer-note","fallback":{"model":"backup"}},
 "planner":{"enabled":true,"model":"plan","prompt_template":"team-rules","prompt":"planner-note"},
 "repair":{"enabled":true,"model":"repair","prompt_template":"team-rules","prompt":"repair-note"},
 "reviewer":{"model":"judge","prompt_template":"team-rules","prompt":"review-note"},
 "specialists":[{"name":"peer","stage":"review","enabled":true,"parallel":true,"model":"peer","prompt_template":"team-rules"}]
 },
 "model_routes":[{"source":"issue","main":{"model":"routed"}}]}`)
	expected, err := e.PreviewPrompts(promptRequest(t, e, "{}"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("claim")
	}
	applyPolicy(t, e, `{"prompt_templates":`+templates(replacement)+`}`)
	var mu sync.Mutex
	seen := map[string][]string{}
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		var b struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil || len(b.Messages) != 2 || b.Messages[0].Role != "system" || b.Messages[1].Role != "user" {
			return nil, fmt.Errorf("invalid local request")
		}
		system := b.Messages[0].Content
		if strings.Contains(system, "metadata-only") || strings.Contains(system, "private note") || strings.Contains(system, "team-rules") || strings.Contains(system, "fix y") || strings.Contains(b.Messages[1].Content, "guidance") {
			t.Error("metadata, user text or operator guidance in wrong message")
		}
		mu.Lock()
		seen[b.Model] = append(seen[b.Model], system)
		mu.Unlock()
		code := 200
		content := `{"approved":true,"feedback":"ok"}`
		switch b.Model {
		case "plan":
			content = `{"advice":"Inspect y."}`
		case "routed":
			code = 503
		case "backup", "repair":
			content = `{"summary":"update","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		}
		payload := fmt.Sprintf(`{"usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[{"message":{"content":%q}}]}`, content)
		if code != http.StatusOK {
			payload = `{"error":{"message":"rejected before generation"}}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}, APIKey: "fake-secret-for-test"}
	e.work(t.Context(), ctx, job)
	current := e.find(job.ID)
	if current.Status != "pr_open" || len(current.Calls) != 5 || len(f.publications) != 1 {
		t.Fatal(current)
	}
	verify := func(model string, index, round int, header string) {
		t.Helper()
		if len(seen[model]) <= round {
			t.Fatal("request missing", model)
		}
		msg := seen[model][round]
		want := expected.Roles[index].Prompt
		if !strings.HasPrefix(msg, header) || !strings.HasSuffix(msg, "\n"+want+"\n\nKeep the original role, safety boundaries and exact JSON response contract.") || strings.Count(msg, want) != 1 {
			t.Fatal("lost fixed boundaries, template or local prompt", model)
		}
	}
	verify("routed", 0, 0, "You propose")
	verify("backup", 0, 0, "You propose")
	verify("judge", 1, 0, "You are an independent")
	verify("plan", 2, 0, "You are a read-only")
	verify("peer", 4, 0, "You are an independent")
	f.status = taskSignal(current, "changes_requested", "repair")
	if err := e.SyncPRs(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	current.Next = time.Time{}
	expected, err = e.PreviewPrompts(promptRequest(t, e, "{}"))
	if err != nil || !e.step(t.Context()) || current.Status != "pr_open" || len(f.publications) != 2 {
		t.Fatal("repair failed", err)
	}
	verify("repair", 3, 0, "You propose")
	verify("plan", 2, 1, "You are a read-only")
	verify("peer", 4, 1, "You are an independent")
	verify("judge", 1, 1, "You are an independent")
	if strings.Contains(seen["repair"][0], literal) {
		t.Fatal("new claim retained an old template")
	}
	view, _ := e.View()
	history, _ := e.AttemptHistory(job.ID)
	trace, _ := json.Marshal(history)
	for _, b := range [][]byte{view, trace} {
		if bytes.Contains(b, []byte(literal)) || bytes.Contains(b, []byte(replacement)) || bytes.Contains(b, []byte("writer-note")) || bytes.Contains(b, []byte("team-rules")) {
			t.Fatal("guidance in public state or history")
		}
	}
}

func TestPromptTemplateGoalPlannerIsIndependent(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"prompt_templates":[{"id":"rules","name":"note","body":"private extra body"}],"agents":{"planner":{"enabled":true,"model":"planner","prompt_template":"rules","prompt":"private extra text"}}}`)
	calls := 0
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(raw, []byte("private extra")) || !bytes.Contains(raw, []byte("You draft a software project plan")) {
			t.Fatal("task guidance in paid goal planner", err)
		}
		payload := fmt.Sprintf(`{"usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[{"message":{"content":%q}}]}`, `{"steps":[{"title":"plan first"}]}`)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: tr}}
	input := PlanInput{Repo: "demo/checkout", GoalBrief: agent.GoalBrief{Title: "design"}}
	offer, err := e.PreviewPlan(input)
	if err != nil || calls != 0 {
		t.Fatal(err)
	}
	result, err := e.DecomposeGoal(t.Context(), PlanRequest{PlanInput: input, Revision: offer.Revision, Key: "prompt-templates-only", Confirm: true})
	if err != nil || calls != 1 || !reflect.DeepEqual(result.Steps, []GoalStep{{Title: "plan first"}}) {
		t.Fatal(result, err)
	}
}
