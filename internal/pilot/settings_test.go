package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func policyPatch(t *testing.T, e *Engine, raw string) SettingsPatch {
	t.Helper()
	p := SettingsPatch{Revision: e.Settings(false).Revision}
	if err := json.Unmarshal([]byte(raw), &p.Values); err != nil {
		t.Fatal(err)
	}
	return p
}
func applyPolicy(t *testing.T, e *Engine, raw string) {
	t.Helper()
	if err := e.UpdateSettings(policyPatch(t, e, raw)); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsPersistConflictAndReset(t *testing.T) {
	e := offline(t)
	base := e.Settings(true)
	wake := e.changed
	applyPolicy(t, e, `{"workers":4,"scan_minutes":30,"scanners":["ci"],"issue_label":"next"}`)
	got := e.Settings(true)
	if got.Config.Workers != 4 || !slices.Equal(got.Config.Scanners, []string{"ci"}) || got.Revision == base.Revision || len(got.Changes) != 1 || !slices.Equal(got.Overrides, []string{"issue_label", "scan_minutes", "scanners", "workers"}) {
		t.Fatalf("unexpected policy %+v", got)
	}
	if !reflect.DeepEqual(base.Config, got.Defaults) || !slices.Contains(base.Config.Scanners, "todo") {
		t.Fatal("mutated original scanners")
	}
	select {
	case <-wake:
	default:
		t.Fatal("did not reschedule timers")
	}
	if err := e.UpdateSettings(SettingsPatch{Revision: base.Revision, Reset: true}); err == nil {
		t.Fatal("accepted stale reset")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := base.Defaults
	cfg.Listen = "127.0.0.1:9001"
	x, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	reloaded := x.Settings(false)
	if reloaded.Config.Workers != 4 || reloaded.Config.Listen != cfg.Listen || len(reloaded.Changes) != 1 || x.paused() {
		t.Fatal("override was not restored after listener change")
	}
	if err := x.UpdateSettings(SettingsPatch{Revision: reloaded.Revision, Reset: true}); err != nil {
		t.Fatal(err)
	}
	reset := x.Settings(false)
	if !reflect.DeepEqual(reset.Config, cfg) || len(reset.Overrides) != 0 || len(reset.Changes) != 2 {
		t.Fatal("defaults not restored")
	}
	if err = x.Close(); err != nil {
		t.Fatal(err)
	}
	y, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer y.Close()
	if !reflect.DeepEqual(y.Settings(false).Config, cfg) {
		t.Fatal("reset did not persist")
	}
}

func TestSettingsDeploymentDrift(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"workers":6}`)
	cfg := e.defaults
	cfg.Workers = 3
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	v := x.Settings(false)
	if !x.paused() || v.Config.Workers != 3 || len(v.Overrides) != 0 || len(v.Changes) != 2 {
		t.Fatalf("stale policy survived deployment drift: %+v", v)
	}
}

func TestSettingsRejectInvalidAndRollback(t *testing.T) {
	e := offline(t)
	base := e.Settings(false)
	for _, raw := range []string{
		`{}`, `{"workers":0}`, `{"workers":65}`, `{"workers":"2"}`, `{"workers":null}`,
		`{"scan_minutes":-1}`, `{"poll_minutes":0}`, `{"max_retries":9}`,
		`{"disabled_repos":["unknown/repo"]}`, `{"disabled_repos":["demo/checkout","demo/checkout"]}`,
		`{"scanners":["ci","ci"]}`, `{"scanners":["unknown"]}`,
		`{"workers":4,"repositories":[]}`, `{"model":"demo-forbidden"}`, `{"model_endpoint":"https://invalid"}`,
		`{"listen":"0.0.0.0:9999"}`, `{"test_command":["shell"]}`, `{"mode":"live"}`, `{"api_key":"private"}`,
	} {
		if err := e.UpdateSettings(policyPatch(t, e, raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	both := policyPatch(t, e, `{"workers":3}`)
	both.Reset = true
	if e.UpdateSettings(both) == nil {
		t.Fatal("accepted reset and override at once")
	}
	applyPolicy(t, e, `{"workers":2}`)
	if !reflect.DeepEqual(e.Settings(false), base) {
		t.Fatal("invalid/no-op patch mutated policy")
	}
	e.path = filepath.Join(t.TempDir(), "missing", "state.json")
	if e.UpdateSettings(policyPatch(t, e, `{"workers":4}`)) == nil {
		t.Fatal("write failure ignored")
	}
	v := e.Settings(false)
	if v.Revision != base.Revision || v.Config.Workers != base.Config.Workers || !v.Runtime.Fault || !e.paused() {
		t.Fatal("failed write applied new settings")
	}
}

func TestDisabledRepositoryBlocksDispatchAndSync(t *testing.T) {
	e, f := liveHarness(t)
	disable := `{"disabled_repos":["demo/checkout"]}`
	enable := `{"disabled_repos":[]}`
	applyPolicy(t, e, disable)
	if e.step(t.Context()) || e.Create("demo/checkout", "new", "") == nil {
		t.Fatal("disabled repository accepted work")
	}
	if _, err := e.ScanRepository(t.Context(), "issue", "demo/checkout"); err == nil {
		t.Fatal("disabled repository accepted scan")
	}
	if n, err := e.Scan(t.Context(), ""); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	applyPolicy(t, e, enable)
	if !e.step(t.Context()) || len(f.publications) != 1 {
		t.Fatal("queued task did not resume")
	}
	task := e.db.Tasks[0]
	f.status.State = "merged"
	f.status.RepoID, f.status.PRID = 17, 123
	f.status.HeadSHA, f.status.HeadRef, f.status.BaseRef = task.Head, task.Branch, task.Base
	applyPolicy(t, e, disable)
	if e.SyncPRs(t.Context(), task.ID) == nil || task.Status != "pr_open" {
		t.Fatal("synced disabled repository")
	}
	applyPolicy(t, e, enable)
	if err := e.SyncPRs(t.Context(), task.ID); err != nil || task.Status != "merged" {
		t.Fatal("sync after re-enable", err)
	}
}

type settingsTransport func(*http.Request) (*http.Response, error)

func (f settingsTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClaimSnapshotsModelsAndPricing(t *testing.T) {
	e, _ := liveHarness(t)
	var calls []string
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		calls = append(calls, body.Model)
		content := `{"summary":"update","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		if len(calls)%2 == 0 {
			content = `{"approved":true,"feedback":"ok"}`
		}
		wire := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, content)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}, nil
	})
	client := &agent.Client{BaseURL: e.cfg.Endpoint, Model: "initial", HTTPClient: &http.Client{Transport: tr}}
	e.models = client
	ctx := t.Context()
	sub, task, ok := e.claim(ctx)
	if !ok {
		t.Fatal("claim")
	}
	applyPolicy(t, e, `{"model":"writer-v2","review_model":"reviewer-v2","input_per_million_usd":2,"output_per_million_usd":3}`)
	e.work(ctx, sub, task)
	if err := e.Create("demo/checkout", "next", ""); err != nil || !e.step(ctx) {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"test", "test", "writer-v2", "reviewer-v2"}) || client.Model != "initial" {
		t.Fatal("model mix across claims", calls)
	}
	if math.Abs(e.db.Spent-0.00068) > 1e-10 || e.reserved != 0 {
		t.Fatal("reservation or billing error", e.db.Spent, e.reserved)
	}
}

type diagnosticForge struct {
	Forge
	calls int
}

func (d *diagnosticForge) CheckBranch(context.Context, string, string) error {
	d.calls++
	return errors.New("private-source-token")
}

func TestDiagnosticsHideSecretsAndCheckActiveSettings(t *testing.T) {
	e, _ := liveHarness(t)
	gh := &diagnosticForge{Forge: e.forge}
	e.forge = gh
	code := 401
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Fatal("unexpected model request")
		}
		body := "private-source-token"
		if code == 200 {
			body = `{"data":[{"id":"new-model"}]}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	e.models = &agent.Client{BaseURL: e.cfg.Endpoint, APIKey: "private-source-token", Model: "original", HTTPClient: &http.Client{Transport: tr}}
	applyPolicy(t, e, `{"model":"new-model"}`)
	got, err := e.Diagnose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal([]any{got, e.Settings(true)})
	if strings.Contains(string(payload), "private-source-token") || gh.calls != 1 || !e.Settings(true).Runtime.ModelKey {
		t.Fatal("diagnostics leaked credentials or skipped checks")
	}
	count := 0
	for _, c := range got {
		if c.Status == "error" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("missing failure status: %+v", got)
	}
	code = 200
	applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
	got, err = e.Diagnose(t.Context())
	if err != nil || gh.calls != 1 || !slices.ContainsFunc(got, func(c Check) bool { return c.Name == "模型服务" && c.Status == "ok" }) {
		t.Fatal(got, err)
	}
	e.diagnosing.Lock()
	defer e.diagnosing.Unlock()
	if _, err = e.Diagnose(t.Context()); err == nil {
		t.Fatal("parallel checks accepted")
	}
}

func TestOnlineWorkerLimitsDuringRun(t *testing.T) {
	e := offline(t)
	e.delay = time.Hour
	applyPolicy(t, e, `{"workers":1}`)
	ids := []string{}
	for _, name := range []string{"first", "second", "third", "fourth"} {
		if err := e.Create("demo/checkout", name, ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.db.Tasks[0].ID)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); e.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("scheduler failed to shut down")
		}
	}()
	waitForWorkers := func(want ...string) {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for {
			e.mu.Lock()
			match := len(e.active) == len(want)
			for _, id := range want {
				match = match && e.active[id] != nil
			}
			e.mu.Unlock()
			if match {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("active jobs never settled at %v", want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitForWorkers(ids[0])
	applyPolicy(t, e, `{"workers":3,"poll_minutes":2}`)
	waitForWorkers(ids[:3]...)
	applyPolicy(t, e, `{"workers":1}`)
	// Existing jobs continue until completion, but no fourth job starts.
	waitForWorkers(ids[:3]...)
	if err := e.Batch(ids[1:3], "cancel"); err != nil {
		t.Fatal(err)
	}
	waitForWorkers(ids[0])
	if _, _, ok := e.claim(ctx); ok {
		t.Fatal("new claim exceeded reduced limit")
	}
	if err := e.Action(ids[0], "cancel"); err != nil {
		t.Fatal(err)
	}
	waitForWorkers(ids[3])
	// Exercise timer resets and concurrent API snapshots under the race detector.
	read := make(chan error, 1)
	go func() {
		for i := 0; i < 20; i++ {
			if _, err := e.View(); err != nil {
				read <- err
				return
			}
			if _, err := json.Marshal(e.Settings(false)); err != nil {
				read <- err
				return
			}
		}
		read <- nil
	}()
	for i := 0; i < 8; i++ {
		applyPolicy(t, e, fmt.Sprintf(`{"scan_minutes":%d,"poll_minutes":%d}`, i%2, i%2+1))
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
}
