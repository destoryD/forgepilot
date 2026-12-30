package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

// Only the local cooldown is implemented. Reads must not run a worker or
// contact GitHub, and the adapter's error text is private.
type queueGateForge struct {
	pilot.Forge
	until time.Time
}

func (f *queueGateForge) RateLimit() error {
	if f.until.IsZero() {
		return nil
	}
	return fmt.Errorf("private-adapter: %w", &forge.RateLimitError{RetryAt: f.until})
}

func queueGateTask(t *testing.T, h http.Handler) string {
	t.Helper()
	accountHTTP(t, h, fixtureRoot, "tasks", `{"repo":"demo/checkout","title":"Check dispatch"}`, 200)
	var page struct{ Tasks []pilot.Task }
	raw := accountHTTP(t, h, fixtureRoot, "v1/tasks", "", 200)
	if json.Unmarshal([]byte(raw), &page) != nil || len(page.Tasks) != 1 || page.Tasks[0].Status != "queued" || page.Tasks[0].ID == "" {
		t.Fatal("missing queued task")
	}
	return "tasks/" + page.Tasks[0].ID
}

func checkNoQueueGate(t *testing.T, raw string) {
	t.Helper()
	for _, field := range []string{`"queue_gate"`, `"github_retry_at"`, `"dispatch_plan"`, "private-adapter"} {
		if strings.Contains(raw, field) {
			t.Fatal("unexpected dispatch detail", field)
		}
	}
}

func TestTaskQueueGateDemoHTTP(t *testing.T) {
	_, h, _ := accountServer(t, fixtureRoot)
	path := queueGateTask(t, h)
	checkNoQueueGate(t, accountHTTP(t, h, fixtureRoot, "v1/"+path, "", 200))
}

func TestTaskQueueGateHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "test", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, repo := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	gh := &queueGateForge{}
	e, err := pilot.Open(cfg, gh, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("unexpected test command")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	path := queueGateTask(t, h)
	mint := func(role string, repos ...string) string {
		t.Helper()
		key, _, err := e.MintForRepos(role, role, 1, repos)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	account := pilot.AccountInput{Username: "dispatch-reader", Name: "reader", Role: "viewer", Repositories: &[]string{"demo/checkout"}}
	invite, _, err := e.InviteAccount(account)
	if err != nil {
		t.Fatal(err)
	}
	const password = "local fixture for queue views"
	if err := e.ActivateAccount(invite, password); err != nil {
		t.Fatal(err)
	}
	session, _, err := e.LoginAccount(account.Username, password)
	if err != nil {
		t.Fatal(err)
	}
	delegates := []string{mint("viewer"), mint("operator"), mint("approver"), session}
	other := mint("viewer", "demo/other")

	get := func(key, prefix, prior string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/"+prefix+path, nil)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		tag := w.Header().Get("ETag")
		if w.Code != status || tag == "" || (tag == prior) != (status == 304) || w.Header().Get("X-State-Tag") == "" ||
			w.Header().Get("Cache-Control") != "no-store" || status == 304 && w.Body.Len() != 0 {
			t.Fatalf("GET %s%s: invalid validator or status %d, want %d", prefix, path, w.Code, status)
		}
		return w
	}
	detail := func(prior, gate string) string {
		t.Helper()
		w := get(fixtureRoot, "v1/", prior, 200)
		var d struct {
			ID, Status string
			Gate       string `json:"queue_gate"`
			Retry      string `json:"github_retry_at"`
			Plan       struct {
				Waves []struct {
					Stage string `json:"stage"`
				} `json:"waves"`
				Reserved float64 `json:"reserved_usd"`
			} `json:"dispatch_plan"`
		}
		raw := w.Body.String()
		if json.Unmarshal(w.Body.Bytes(), &d) != nil || "tasks/"+d.ID != path || d.Status != "queued" || d.Gate != gate ||
			strings.Contains(raw, "private-adapter") {
			t.Fatalf("unexpected task detail, got gate %q want %q", d.Gate, gate)
		}
		if len(d.Plan.Waves) < 2 || d.Plan.Waves[len(d.Plan.Waves)-1].Stage != "review" || d.Plan.Reserved <= 0 {
			t.Fatalf("missing live dispatch plan at gate %q", gate)
		}
		if gate == "github" {
			if d.Retry != gh.until.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("deadline %q does not match UTC cooldown", d.Retry)
			}
		} else if strings.Contains(raw, `"github_retry_at"`) {
			t.Fatal("inactive gate exposed GitHub deadline")
		}
		tag := w.Header().Get("ETag")
		alias := get(fixtureRoot, "", "", 200)
		if alias.Header().Get("ETag") != tag || alias.Body.String() != raw ||
			get(fixtureRoot, "", tag, 304).Header().Get("X-State-Tag") != w.Header().Get("X-State-Tag") {
			t.Fatal("task detail changed between API aliases")
		}
		return tag
	}

	state, _ := e.Changes()
	ready := detail("", "ready")
	gh.until = time.Now().Truncate(time.Second).Add(5*time.Minute + 123456789*time.Nanosecond).In(time.FixedZone("offset", -5*3600))
	cooling := detail(ready, "github")
	for _, key := range delegates {
		w := get(key, "v1/", cooling, 200)
		checkNoQueueGate(t, w.Body.String())
		get(key, "", w.Header().Get("ETag"), 304)
	}
	checkNoQueueGate(t, accountHTTP(t, h, other, path, "", 404))
	checkNoQueueGate(t, accountHTTP(t, h, "", path, "", 401))
	for _, projection := range []string{"state", "state?view=summary", "state?view=report", "tasks"} {
		checkNoQueueGate(t, accountHTTP(t, h, fixtureRoot, "v1/"+projection, "", 200))
	}
	// An extension affects the admin detail even when neither queue nor
	// task changed. Other readers must not see a new validator for it.
	readerTag := get(delegates[0], "", "", 200).Header().Get("ETag")
	gh.until = gh.until.Add(time.Nanosecond)
	extended := detail(cooling, "github")
	get(delegates[0], "v1/", readerTag, 304)
	if current, _ := e.Changes(); current != state {
		t.Fatal("cooldown reads changed the dashboard generation")
	}
	accountHTTP(t, h, fixtureRoot, "pause", `{"paused":true}`, 200)
	paused := detail(extended, "paused")
	accountHTTP(t, h, fixtureRoot, "v1/pause", `{"paused":false}`, 200)
	resumed := detail(paused, "github")
	gh.until = time.Time{}
	detail(resumed, "ready")
	accountHTTP(t, h, fixtureRoot, path+"/pause", "{}", 200)
	detail("", "task_paused")
	accountHTTP(t, h, fixtureRoot, path+"/cancel", "{}", 200)
	checkNoQueueGate(t, accountHTTP(t, h, fixtureRoot, "v1/"+path, "", 200))
}
