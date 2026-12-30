package pilot

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Exercise the actual deployment decoder and the online editor separately.
func teamHarness(t *testing.T) (*Engine, *recorder) {
	t.Helper()
	old, f := liveHarness(t)
	cfg := configFields(old.defaults)
	cfg["model_providers"] = json.RawMessage(`[
		{"id":"partner","endpoint":"https://partner.invalid/api"},
		{"id":"local","endpoint":"http://localhost:1234/v1","anonymous":true}
	]`)
	cfg["agents"] = json.RawMessage(`{"main":{"model":"deployed","temperature":0},"planner":{"enabled":true}}`)
	cfg["workflow"] = json.RawMessage(`{"manual_ci":true,"branch_group":"stable"}`)
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	e, err := Open(c, f, f, old.test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, f
}

func TestTeamDispatchReviewVetoAndRepair(t *testing.T) {
	e, f := teamHarness(t)
	applyPolicy(t, e, `{"review_model":"critic","agents":{
		"main":{"model":"compose","max_tokens":600,"context_kib":16,"input_per_million_usd":2,"output_per_million_usd":3},
		"planner":{"enabled":true,"model":"architect","provider":"local"},
		"repair":{"enabled":true,"model":"repair","provider":"partner","context_kib":32,"max_tokens":750,"input_per_million_usd":6,"output_per_million_usd":7},
		"reviewer":{"provider":"partner","input_per_million_usd":8,"output_per_million_usd":9},
		"specialists":[
			{"name":"Checks","stage":"review","enabled":true,"model":"audit","provider":"local","input_per_million_usd":10,"output_per_million_usd":11},
			{"name":"Disabled","stage":"plan","enabled":false,"model":"unused"},
			{"name":"Index","stage":"plan","enabled":true,"model":"index","provider":"partner","prompt":"check references","input_per_million_usd":4,"output_per_million_usd":5}
		]
	}}`)
	keys := map[string]string{"partner": "partner-secret", "local": "unused-secret"}
	e.SetProviderKeys(keys)
	keys["partner"] = "changed"

	// The more expensive of the two writers is reserved once. The plan
	// and review stages have distinct default context and completion sizes.
	const (
		planInput   = 48*1024 + 2656
		reviewInput = 64*1024 + 2656
		repairInput = 32*1024 + 2656
		reserve     = (planInput + 2048 + planInput*4 + 2048*5 + repairInput*6 + 750*7 +
			reviewInput*8 + 1536*9 + reviewInput*10 + 1536*11) / 1e6
	)
	if math.Abs(e.cfg.reservation()-reserve) > 1e-10 {
		t.Fatalf("incorrect team reservation %v", e.cfg.reservation())
	}
	if err := e.UpdateSettings(policyPatch(t, e, fmt.Sprintf(`{"daily_usd":%.8f}`, reserve-0.000001))); err == nil {
		t.Fatal("accepted a daily budget smaller than one attempt")
	}
	type call struct {
		name, stage, provider, model string
		tokens, microUSD             int
	}
	first := []call{
		{"规划", "plan", "local", "architect", 2048, 110},
		{"Index", "plan", "partner", "index", 2048, 450},
		{"主 Agent", "code", "default", "compose", 600, 230},
		{"审查", "review", "partner", "critic", 1536, 890},
		{"Checks", "review", "local", "audit", 1536, 1110},
	}
	want := append(first, first...)
	want[len(first)+2] = call{"返修", "code", "partner", "repair", 750, 670}
	urls := map[string]string{"default": e.cfg.Endpoint, "partner": "https://partner.invalid/api", "local": "http://localhost:1234/v1"}
	auth := map[string]string{"default": "Bearer primary-secret", "partner": "Bearer partner-secret", "local": ""}
	n := 0
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if n >= len(want) {
			t.Fatal("unexpected extra call")
		}
		i, w := n, want[n]
		n++
		var body struct {
			Model    string
			Tokens   int `json:"max_tokens"`
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.URL.String() != urls[w.provider]+"/chat/completions" ||
			r.Header.Get("Authorization") != auth[w.provider] || body.Model != w.model || body.Tokens != w.tokens {
			t.Fatalf("call %d routed to wrong model, endpoint or credential: %s %s", i, r.URL, body.Model)
		}
		if len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[1].Role != "user" {
			t.Fatal("unexpected message roles")
		}
		system := body.Messages[0].Content
		var user struct {
			Advice, Feedback string
			Changes          []json.RawMessage
		}
		if err := json.Unmarshal([]byte(body.Messages[1].Content), &user); err != nil {
			t.Fatal(err)
		}
		advice := "[规划] plan-note\n[Index] index-note\n"
		switch w.model {
		case "architect":
			advice = ""
		case "index":
			advice = "[规划] plan-note\n"
		}
		if user.Advice != advice || strings.Contains(system, "-note") ||
			strings.Contains(system, "check references") != (w.model == "index") || (len(user.Changes) > 0) != (w.stage == "review") {
			t.Fatalf("call %d: incorrect task context or guidance %+v", i, user)
		}
		if strings.Contains(user.Feedback, "fix condition") != (i >= len(first)) || strings.Contains(system, "fix condition") {
			t.Fatalf("call %d: wrong feedback %q", i, user.Feedback)
		}
		content := `{"summary":"update","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		switch w.model {
		case "architect":
			content = `{"advice":"plan-note"}`
		case "index":
			content = `{"advice":"index-note"}`
		case "critic", "audit":
			content = `{"approved":true,"feedback":"ok"}`
			if i == len(first)-1 {
				content = `{"approved":false,"feedback":"fix condition"}`
			}
		}
		wire := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, content)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}, nil
	})
	e.models = &agent.Client{BaseURL: e.cfg.Endpoint, APIKey: "primary-secret", HTTPClient: &http.Client{Transport: tr}}
	ctx := t.Context()
	job := e.db.Tasks[0]
	if !e.step(ctx) || n != len(first) || len(f.publications) != 0 || len(e.db.Pending) != 0 ||
		e.db.PRs != 0 || job.Status != "queued" || !strings.Contains(job.Feedback, "Checks") {
		t.Fatalf("specialist veto was not enforced: %+v", job)
	}
	job.Next = time.Time{}
	sub, task, ok := e.claim(ctx)
	if !ok || math.Abs(e.reserved-reserve) > 1e-10 {
		t.Fatal("repair budget was not reserved", e.reserved)
	}
	applyPolicy(t, e, `{"agents":{}}`)
	e.work(ctx, sub, task)
	if n != len(want) || len(job.Calls) != n || len(f.publications) != 1 || job.Status != "pr_open" || e.reserved != 0 {
		t.Fatalf("repair did not use its claimed team: %+v", job)
	}
	total := 0
	for i, r := range job.Calls {
		w := want[i]
		total += w.microUSD
		if r.Status != "ok" || bool(r.ReviewRejected) != (i == len(first)-1) ||
			r.Attempt != 1+i/len(first) || r.Name != w.name || r.Model != w.model ||
			r.Provider != w.provider || r.Stage != w.stage || r.Usage != (agent.Usage{Input: 100, Output: 10}) ||
			math.Abs(r.Cost*1e6-float64(w.microUSD)) > 1e-8 {
			t.Fatalf("bad trace or charge at %d: %+v", i, r)
		}
	}
	if math.Abs(job.Cost*1e6-float64(total)) > 1e-8 || job.Cost != e.db.Spent {
		t.Fatalf("actual cost %v / %v", job.Cost, e.db.Spent)
	}
	state, err := os.ReadFile(e.path)
	if err != nil || strings.Contains(string(state), "-secret") || strings.Contains(string(state), "-note") {
		t.Fatal("keys or private plan stored in task state", err)
	}
}

func TestTeamProviderWithoutKeyDoesNotFallBack(t *testing.T) {
	e, f := teamHarness(t)
	applyPolicy(t, e, `{"agents":{"main":{"provider":"partner"}}}`)
	e.models = &agent.Client{APIKey: "primary-secret", HTTPClient: &http.Client{Transport: settingsTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("missing provider key did not stop outbound request")
		return nil, nil
	})}}
	if !e.step(t.Context()) || len(f.publications) != 0 || e.db.Spent != 0 || !strings.Contains(e.db.Tasks[0].Feedback, "partner") {
		t.Fatal("missing partner credential not reported", e.db.Tasks[0])
	}
}

func TestTeamProviderTrustBoundary(t *testing.T) {
	e, _ := teamHarness(t)
	for _, p := range []Provider{
		{ID: "partner", Endpoint: "https://duplicate.invalid"},
		{ID: "default", Endpoint: "https://replacement.invalid"},
		{ID: "external", Endpoint: "http://external.invalid"},
		{ID: "user", Endpoint: "https://name:pass@external.invalid"},
		{ID: "query", Endpoint: "https://external.invalid?token=secret"},
		{ID: "fragment", Endpoint: "https://external.invalid/#secret"},
	} {
		c := e.cfg
		c.Providers = append(c.Providers, p)
		if err := c.Validate(); err == nil {
			t.Errorf("accepted unsafe provider %q", p.ID)
		}
	}
}

func TestTeamSettingsValidationReplacementAndReset(t *testing.T) {
	e, f := teamHarness(t)
	base := e.Settings(false)
	for _, bad := range []string{
		`{"model_providers":[]}`,
		`{"agents":{"main":{"provider":"unknown"}}}`,
		`{"agents":{"repair":{"endpoint":"https://untrusted.invalid"}}}`,
		`{"agents":{"planner":{"temperature":4}}}`,
		`{"agents":{"specialists":[{"name":"审查","stage":"plan"}]}}`,
		`{"agents":{"specialists":[{"name":"Checks","stage":"plan"},{"name":"checks","stage":"review"}]}}`,
		`{"agents":{"specialists":[{"name":"Checks","stage":"code"}]}}`,
	} {
		if err := e.UpdateSettings(policyPatch(t, e, bad)); err == nil || !reflect.DeepEqual(base, e.Settings(false)) {
			t.Fatalf("invalid settings changed state: %s", bad)
		}
	}
	applyPolicy(t, e, `{"agents":{"main":{"provider":"partner"},"specialists":[{"name":"Inspect","stage":"review","enabled":true}]},"workflow":{"scan_limit":2}}`)
	got := e.Settings(false)
	if got.Config.Team.Main.Model != "" || got.Config.Team.Main.Temperature != nil || got.Config.Team.Planner.Enabled ||
		got.Config.Workflow.ManualCI || got.Config.Workflow.BranchGroup != "" || got.Defaults.Team.Main.Model != "deployed" ||
		!got.Defaults.Team.Planner.Enabled || !got.Defaults.Workflow.ManualCI {
		t.Fatal("nested editor inherited stale fields or mutated deployment")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(base.Defaults, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !reflect.DeepEqual(restored.cfg, got.Config) || restored.db.Paused {
		t.Fatal("team not restored after restart")
	}
	if err := restored.UpdateSettings(SettingsPatch{Revision: got.Revision, Reset: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.cfg, base.Config) || len(restored.Settings(false).Overrides) != 0 {
		t.Fatal("deployment reset failed")
	}
}

func TestTeamInactiveModelInheritance(t *testing.T) {
	for _, role := range []string{"planner", "repair", "specialists"} {
		t.Run(role, func(t *testing.T) {
			e, _ := liveHarness(t)
			patch := func(enabled bool, model string) string {
				row := fmt.Sprintf(`"enabled":%t,"model":%q,"fallback":{"provider":"","model":"writer-b"}`, enabled, model)
				profile := "{" + row + "}"
				if role == "specialists" {
					profile = `[{"name":"Audit","stage":"review",` + row + "}]"
				}
				return fmt.Sprintf(`{"agents":{"main":{"model":"writer-b"},%q:%s}}`, role, profile)
			}
			applyPolicy(t, e, patch(false, ""))
			applyPolicy(t, e, `{"workers":3}`)
			valid := e.Settings(false)
			for _, input := range []string{patch(true, ""), patch(false, "writer-b")} {
				err := e.UpdateSettings(policyPatch(t, e, input))
				if err == nil || !strings.Contains(err.Error(), "备用模型与主模型重复") ||
					!reflect.DeepEqual(valid, e.Settings(false)) {
					t.Fatal("duplicate effective or explicit model changed settings", err)
				}
			}
			applyPolicy(t, e, patch(true, "writer-a"))
			path := e.cfg.route(role == "repair")
			got := path.writer
			switch role {
			case "planner":
				got = path.before[0]
			case "specialists":
				got = path.after[1]
			}
			if got.profile.Model != "writer-a" || got.fallback().profile.Model != "writer-b" {
				t.Fatal("enabled role did not use both selected models")
			}
		})
	}
}

func TestTeamRoleDefaultsAndLegacyReservation(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"input_per_million_usd":3,"output_per_million_usd":7}`)
	if math.Abs(e.cfg.reservation()-(120000*3+9728*7)/1e6) > 1e-10 {
		t.Fatal("legacy code and review estimate changed")
	}
	applyPolicy(t, e, `{"review_model":"legacy-review","agents":{
		"main":{"model":"writer"},"repair":{"enabled":true},"planner":{"enabled":true},
		"reviewer":{"model":"reviewer"},"specialists":[
			{"name":"Notes","stage":"plan","enabled":true},
			{"name":"QA","stage":"review","enabled":true}
		]}}`)
	path := e.cfg.route(true)
	if len(path.before) != 2 || len(path.after) != 2 || path.writer.profile.Model != "writer" ||
		path.before[0].profile.Model != "writer" || path.before[1].profile.Model != "writer" ||
		path.after[0].profile.Model != "reviewer" || path.after[1].profile.Model != "legacy-review" {
		t.Fatalf("incorrect stage model defaults %+v", path)
	}
}

func TestTeamLegacySettingsKeepOverrides(t *testing.T) {
	// Deployment snapshot before agents, model_providers and workflow existed.
	const legacy = `{
		"mode":"demo","listen":"","data_dir":"",
		"repositories":[{"name":"demo/checkout","base":"main","paths":["checkout/"],"test_image":"","test_command":null}],
		"issue_label":"forgepilot","workers":2,"daily_tasks":20,"daily_prs":5,"max_retries":2,"timeout_minutes":20,
		"scan_minutes":0,"poll_minutes":5,"scanners":["issue","todo","duplicate","missing_test"],
		"max_files":5,"max_lines":300,"model_endpoint":"","model":"","review_model":"","daily_usd":10,
		"input_per_million_usd":0,"output_per_million_usd":0,"require_approval":false,"disabled_repos":null
	}`
	var c Config
	if err := json.Unmarshal([]byte(legacy), &c); err != nil {
		t.Fatal(err)
	}
	c.Listen = "127.0.0.1:8080"
	c.Data = t.TempDir()
	state := fmt.Sprintf(`{"mode":"demo","settings":{"base":"%s","values":{"workers":7},"version":3}}`, digest(json.RawMessage(legacy)))
	if err := os.WriteFile(filepath.Join(c.Data, "demo.json"), []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(c, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.db.Paused || e.cfg.Workers != 7 || e.db.Settings.Version != 3 {
		t.Fatal("legacy overrides discarded on upgrade")
	}
}
