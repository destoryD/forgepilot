package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

// The two attempts use distinct policies. Their state is resolved at read
// time, while their version numbers must stay fixed at dispatch.
func TestAttemptSettingsHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/private-adapter"
	cfg.Approval, cfg.Retries, cfg.InputPrice, cfg.OutputPrice = true, 0, 1, 1
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	repo := &planIndexForge{files: map[string]string{"src/x": "original"}}
	model := &lessonModels{} // first review refuses, second approves
	tester := func(_ context.Context, _ string, _ []string, files map[string]string) (string, error) {
		if !strings.HasPrefix(files["src/x"], "body-") {
			return "", fmt.Errorf("missing proposed change")
		}
		return "", nil
	}
	var task, operator, scoped, outside, viewer, approver string
	private := []string{fixtureRoot, "private-adapter", `"settings_at_claim"`, `"revision"`}
	check := func(phase string, states ...string) {
		t.Helper()
		e, err := pilot.Open(cfg, repo, model, tester)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		h := Handler(e, fixtureRoot)
		// Inspect the wire representation independently of AttemptView so
		// accidental omission of version zero or a null projection is visible.
		get := func(prefix, token, origin string, status int, want ...string) {
			t.Helper()
			url := "http://localhost/api/" + prefix + "attempts?id=" + strings.TrimPrefix(task, "tasks/")
			r := httptest.NewRequest(http.MethodGet, url, nil)
			r.Header.Set("Origin", origin)
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != status || w.Header().Get("X-API-Version") != "1" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: unexpected attempts response %d, wanted %d", phase, w.Code, status)
			}
			raw := w.Body.String()
			for _, s := range private {
				if strings.Contains(raw, s) {
					t.Fatal("exposed private attempt settings", phase)
				}
			}
			if status != 200 {
				if strings.Contains(raw, `"attempts"`) || strings.Contains(raw, `"settings_snapshot"`) || strings.Contains(raw, `"settings_comparison"`) {
					t.Fatal("history in denied response")
				}
				return
			}
			var result struct {
				Attempts []struct {
					Attempt    int
					Status     string
					Snapshot   json.RawMessage `json:"settings_snapshot"`
					Comparison json.RawMessage `json:"settings_comparison"`
				}
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Attempts == nil || len(result.Attempts) != len(want) {
				t.Fatal("wrong history length", phase)
			}
			for i, row := range result.Attempts {
				n := len(want) - i
				if row.Attempt != n || n == 1 && row.Status != "failed" || n == 2 && row.Status != "awaiting_approval" {
					t.Fatal("attempt order or outcome changed", phase)
				}
				if token == fixtureRoot && want[i] == "retained" {
					var summary map[string]json.RawMessage
					if json.Unmarshal(row.Comparison, &summary) != nil || len(summary) != 2 ||
						string(summary["current_version"]) != "1" || string(summary["changed_fields"]) != `["workers"]` {
						t.Fatalf("%s: expected only the worker setting name on attempt %d", phase, n)
					}
				} else if row.Comparison != nil {
					t.Fatalf("%s: unexpected configuration comparison on attempt %d", phase, n)
				}
				if token != fixtureRoot {
					if row.Snapshot != nil {
						t.Fatal("operator received administrator metadata")
					}
					continue
				}
				var snapshot map[string]json.RawMessage
				if json.Unmarshal(row.Snapshot, &snapshot) != nil || len(snapshot) != 2 ||
					string(snapshot["version"]) != strconv.Itoa(n-1) || string(snapshot["state"]) != strconv.Quote(want[i]) {
					t.Fatalf("%s: wrong settings projection for attempt %d", phase, n)
				}
			}
		}
		const origin = "http://localhost"
		if phase == "dispatch" {
			mint := func(label, role string, repos ...string) string {
				t.Helper()
				token, _, err := e.MintForRepos(label, role, 1, repos)
				if err != nil {
					t.Fatal(err)
				}
				private = append(private, token)
				return token
			}
			operator = mint("operator", "operator")
			scoped = mint("scoped", "operator", "demo/checkout")
			outside = mint("outside", "operator", "demo/other")
			viewer = mint("viewer", "viewer")
			approver = mint("approver", "approver")
			task = queueGateTask(t, h)
			initial := e.Settings(true).Revision
			private = append(private, initial)
			runLessonTask(t, e, h, task, "failed")
			get("", fixtureRoot, origin, 200, "current")
			body := fmt.Sprintf(`{"revision":%q,"values":{"workers":3}}`, initial)
			accountHTTP(t, h, fixtureRoot, "v1/settings", body, 200)
			revision := e.Settings(true).Revision
			if revision == initial {
				t.Fatal("configuration did not change")
			}
			private = append(private, revision)
			get("v1/", fixtureRoot, origin, 200, "retained")
			accountHTTP(t, h, scoped, "v1/"+task+"/retry", "{}", 200)
			runLessonTask(t, e, h, task, "awaiting_approval")
		}
		read := func() []byte {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(cfg.Data, "live.json"))
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		before := read()
		for _, prefix := range []string{"", "v1/"} {
			get(prefix, fixtureRoot, origin, 200, states...)
			get(prefix, operator, origin, 200, states...)
			get(prefix, scoped, origin, 200, states...)
			for _, key := range []string{viewer, approver, outside} {
				get(prefix, key, origin, 403)
			}
			get(prefix, "", origin, 401)
			get(prefix, fixtureRoot, "https://other.invalid", 403)
		}
		for _, path := range []string{task, "v1/state", "state?view=summary", "v1/state?view=report"} {
			raw := accountHTTP(t, h, fixtureRoot, path, "", 200)
			if strings.Contains(raw, `"settings_at_claim"`) || strings.Contains(raw, `"settings_snapshot"`) || strings.Contains(raw, `"settings_comparison"`) {
				t.Fatal("snapshot escaped history", path)
			}
		}
		if !bytes.Equal(before, read()) {
			t.Fatal("history read mutated the volume", phase)
		}
	}
	check("dispatch", "current", "retained")
	check("restart", "current", "retained")
	// Replacing a deployment invalidates the online version history, but
	// must not reassign either dispatch to the replacement configuration.
	cfg.Label = "new-label"
	check("replaced", "unavailable", "unavailable")
	cfg.Repos[0].ExcludePaths = []string{"src/x"}
	check("restricted")
	if model.writes != 2 || model.reviews != 2 || repo.snapshots != 2 {
		t.Fatal("reading history dispatched work")
	}
}

func TestLegacyAttemptSettingsHTTP(t *testing.T) {
	const legacy = `{
		"schema_version":10,"mode":"live","paused":true,
		"tasks":[{"id":"old1","repo":"demo/checkout","base":"main","branch":"fp/old1","status":"failed","attempt":2,"max_attempts":2}],
		"history":{"old1":[
			{"attempt":1,"status":"failed","started_at":"2026-01-01T00:00:00Z","finished_at":"2026-01-01T00:01:00Z"},
			{"attempt":2,"status":"failed","replay":true,"started_at":"2026-01-01T00:02:00Z","finished_at":"2026-01-01T00:03:00Z"}
		]}
	}`
	e, _ := webhookServerSnapshot(t, []byte(legacy))
	h := Handler(e, fixtureRoot)
	for _, prefix := range []string{"", "v1/"} {
		raw := accountHTTP(t, h, fixtureRoot, prefix+"attempts?id=old1", "", 200)
		var results struct{ Attempts []pilot.AttemptView }
		if json.Unmarshal([]byte(raw), &results) != nil || len(results.Attempts) != 2 || !results.Attempts[0].Replay ||
			strings.Contains(raw, `"settings_snapshot"`) || strings.Contains(raw, `"settings_at_claim"`) || strings.Contains(raw, `"settings_comparison"`) {
			t.Fatal("invented settings for a legacy or publication-only attempt")
		}
	}
}
