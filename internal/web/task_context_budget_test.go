package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func TestManualContextProjectionHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "writer", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Team = &pilot.AgentTeam{Reviewer: agent.Profile{ContextKiB: 8, Prompt: "internal review instruction"}}
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
	gh := &planIndexForge{files: map[string]string{"src/x": "old"}}
	open := func() *pilot.Engine {
		t.Helper()
		e, err := pilot.Open(cfg, gh, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("unexpected sandbox")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	defer func() { e.Close() }()
	h := Handler(e, fixtureRoot)
	token, _, err := e.MintForRepos("check", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	input := strings.Repeat("验", 3998) + "结尾"
	accountHTTP(t, h, token, "v1/tasks", fmt.Sprintf(`{"repo":"demo/checkout","title":"核对任务","description":%q}`, input), 200)
	var list struct{ Tasks []pilot.Task }
	raw := accountHTTP(t, h, fixtureRoot, "v1/tasks", "", 200)
	if json.Unmarshal([]byte(raw), &list) != nil || len(list.Tasks) != 1 || strings.Contains(raw, "context_limit_stage") {
		t.Fatal("unexpected list projection")
	}
	path := "v1/tasks/" + list.Tasks[0].ID
	get := func(token, tag, want string, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		next := w.Header().Get("ETag")
		if w.Code != status || next == "" || (next == tag) != (status == 304) {
			t.Fatal("unexpected validator", status, w.Code)
		}
		if status == 304 {
			if w.Body.Len() != 0 {
				t.Fatal("returned cached body")
			}
			return next
		}
		var data struct {
			Status, Description string
			Plan                *struct {
				Stage string `json:"context_limit_stage"`
			} `json:"dispatch_plan"`
		}
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Status != "queued" || data.Description != input ||
			strings.Contains(w.Body.String(), "internal review instruction") {
			t.Fatal("invalid or unsafe projection")
		}
		if token != fixtureRoot {
			if data.Plan != nil || strings.Contains(w.Body.String(), "context_limit_stage") {
				t.Fatal("operator saw role limits")
			}
		} else if data.Plan == nil || data.Plan.Stage != want {
			t.Fatal("wrong static warning", want)
		}
		return next
	}
	tag := get(fixtureRoot, "", "review", 200)
	get(fixtureRoot, tag, "", 304)
	get(token, tag, "", 200)
	var settings pilot.SettingsView
	if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, "v1/settings", "", 200)), &settings) != nil {
		t.Fatal("invalid settings")
	}
	newLimit := fmt.Sprintf(`{"revision":%q,"values":{"agents":{"reviewer":{"context_kib":32,"prompt":"internal review instruction"}}}}`, settings.Revision)
	accountHTTP(t, h, token, "v1/settings", newLimit, 403)
	get(fixtureRoot, tag, "", 304)
	accountHTTP(t, h, fixtureRoot, "v1/settings", newLimit, 200)
	next := get(fixtureRoot, tag, "", 200)
	get(fixtureRoot, next, "", 304)
	e.Close()
	e = open()
	h = Handler(e, fixtureRoot)
	get(fixtureRoot, "", "", 200)
	get(token, "", "", 200)
	if gh.snapshots != 0 {
		t.Fatal("displaying the plan fetched source")
	}
}
