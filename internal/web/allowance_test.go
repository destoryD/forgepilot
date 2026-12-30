package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

func readAllowance(t *testing.T, h http.Handler, token, path string) pilot.AllowanceStatus {
	t.Helper()
	raw := accountHTTP(t, h, token, path, "", 200)
	if strings.Contains(raw, "private-") {
		t.Fatal("allowance view leaked deployment or task data")
	}
	fields := func(data []byte, allow string) {
		t.Helper()
		var obj map[string]json.RawMessage
		if json.Unmarshal(data, &obj) != nil || len(obj) != len(strings.Fields(allow)) {
			t.Fatal("unexpected allowance fields")
		}
		for _, name := range strings.Fields(allow) {
			if len(obj[name]) == 0 || string(obj[name]) == "null" {
				t.Fatal("missing allowance field", name)
			}
		}
	}
	fields([]byte(raw), "mode day daily_usd spent_usd reserved_usd available_usd unattributed_usd workers running model_concurrency active_calls queue_status blocked roles")
	var envelope struct{ Roles []json.RawMessage }
	var result pilot.AllowanceStatus
	if json.Unmarshal([]byte(raw), &envelope) != nil || json.Unmarshal([]byte(raw), &result) != nil || result.Roles == nil {
		t.Fatal("invalid allowance response")
	}
	if _, err := time.Parse(time.DateOnly, result.Day); err != nil {
		t.Fatal("invalid UTC day")
	}
	for _, role := range envelope.Roles {
		fields(role, "slot configured enabled daily_usd attempt_usd spent_usd reserved_usd available_usd max_concurrency effective_concurrency active_calls blocked")
	}
	return result
}

func TestAllowanceHTTPDemo(t *testing.T) {
	e, h, _ := accountServer(t, "")
	if err := e.Create("demo/checkout", "private-title", "private-body"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"allowance", "v1/allowance"} {
		v := readAllowance(t, h, "", path)
		if v.Mode != "demo" || v.QueueStatus != "demo" || len(v.Roles) != 0 || v.Daily != 0 || v.Spent != 0 ||
			v.Available != 0 || v.Reserved != 0 || v.Blocked != 0 || v.ActiveCalls != 0 || v.Workers != 2 {
			t.Fatal("demo reported paid activity", v)
		}
	}
}

func TestAllowanceHTTPAuthorization(t *testing.T) {
	const root = "private-admin"
	cfg := pilot.Defaults()
	cfg.Data, cfg.Mode, cfg.Model, cfg.Endpoint = t.TempDir(), "live", "private-default", "https://private-endpoint.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice, cfg.Budget, cfg.ModelConcurrency = 1, 1, 5, 2
	cfg.Repos = []pilot.Repo{{Name: "private-org/first", Base: "main", Paths: []string{"private-src/"}, Image: "private-sandbox", Command: []string{"private-test"}}}
	cfg.Team = &pilot.AgentTeam{
		Main:        agent.Profile{Model: "private-model", Prompt: "private-guidance", DailyUSD: 3, AttemptUSD: .5, Concurrency: 1},
		Specialists: []pilot.Specialist{{Name: "private-role", Stage: "review", OptionalAgent: pilot.OptionalAgent{Enabled: true}}},
	}
	var offline struct{ pilot.Forge }
	e, err := pilot.Open(cfg, offline, &agent.Client{APIKey: "private-provider-key"}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("GET ran a repository test")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.Create(cfg.Repos[0].Name, "private-title", "private-body"); err != nil {
		t.Fatal(err)
	}
	h := Handler(e, root)
	paths := []string{"allowance", "v1/allowance"}
	for _, role := range []string{"operator", "approver", "viewer"} {
		for _, scope := range [][]string{nil, {cfg.Repos[0].Name}} {
			token, _, err := e.MintForRepos(role, role, 1, scope)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				if strings.Contains(accountHTTP(t, h, token, path, "", 403), "active_calls") {
					t.Fatal("delegated credential received a quota")
				}
				r := httptest.NewRequest("HEAD", "/api/"+path, nil)
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != 403 {
					t.Fatal("HEAD authorization", w.Code)
				}
			}
		}
	}
	tag, _ := e.Changes()
	for _, path := range paths {
		accountHTTP(t, h, "", path, "", 401)
		accountHTTP(t, h, "invalid", path, "", 401)
		accountHTTP(t, h, root, path, "{}", 404)
		v := readAllowance(t, h, root, path)
		if v.Mode != "live" || v.QueueStatus != "checked" || v.Daily != 5 || v.Available != 5 || v.ModelConcurrency != 2 ||
			v.Blocked != 0 || v.ActiveCalls != 0 || len(v.Roles) != 5 || v.Roles[0].Daily != 3 || v.Roles[0].Attempt != .5 ||
			v.Roles[0].Available != 3 || v.Roles[0].MaxConcurrency != 1 || v.Roles[4].Slot != "specialist:1" || !v.Roles[4].Enabled {
			t.Fatal("wrong admin allowance view", v)
		}
	}
	if after, _ := e.Changes(); after != tag {
		t.Fatal("allowance read changed view generation")
	}
	e.SetRunnerProbe(func(context.Context) error {
		t.Fatal("allowance read invoked runner check")
		return nil
	})
	if readAllowance(t, h, root, "allowance").QueueStatus != "runner" {
		t.Fatal("ignored runner gate")
	}
}
