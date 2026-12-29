package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
	"forgepilot/internal/testhttp"
)

func TestSyncFailedPRHTTP(t *testing.T) {
	const id, repo = "abcdef0123456789", "demo/checkout"
	const payload = `{"id":"` + id + `","check_failed":true}`
	const staleID = "1111111111111111"
	const repoID, pullID = 9007199254740993, 9007199254740995
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var reads atomic.Int32
	github := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
		n := reads.Add(1)
		target, number, observed := id, 9, int64(pullID)
		if n == 4 {
			target, number, observed = staleID, 10, pullID+1
		}
		if r.Method != "GET" || r.URL.RequestURI() != fmt.Sprintf("/repos/demo/checkout/pulls/%d", number) || r.Header.Get("Authorization") != "Bearer fixture-test" {
			t.Errorf("unexpected GitHub operation %s %s", r.Method, r.URL)
			http.Error(w, "unexpected", 400)
			return
		}
		state := `"state":"open","merged":false`
		switch n {
		case 2:
			observed++
		case 3, 4:
			state = `"state":"closed","merged":false,"closed_at":"2026-05-04T03:02:01Z"`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":%d,"number":%d,%s,"html_url":"https://github.com/demo/checkout/pull/%d",
			"head":{"ref":"forgepilot/%s","sha":"%s","repo":{"id":%d,"full_name":"demo/checkout"}},
			"base":{"ref":"main","sha":"%s","repo":{"id":%d,"full_name":"demo/checkout"}}}`,
			observed, number, state, number, target, head, repoID, base, repoID)
	})
	old := http.DefaultTransport
	http.DefaultTransport = github.Client.Transport
	defer func() { http.DefaultTransport = old }()
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{repo, "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	task := &pilot.Task{ID: id, Key: id, Source: "manual", Repo: repo, Base: "main", Branch: "forgepilot/" + id,
		Head: head, Number: 9, PR: "https://github.com/demo/checkout/pull/9", Status: "failed", Error: "repair failed",
		Archived: true, Cost: 0.42, Attempt: 2, Max: 2, Files: []string{"src/new"}, Diff: "unsent"}
	task.PathInfo.Published = []string{"src/original"}
	stale := *task
	stale.ID, stale.Key, stale.Status, stale.Archived = staleID, staleID, "pr_open", false
	stale.Branch, stale.Number, stale.PR = "forgepilot/"+staleID, 10, "https://github.com/demo/checkout/pull/10"
	raw, err := json.Marshal(pilot.State{Mode: "live", Paused: true, Schema: 9, Tasks: []*pilot.Task{task, &stale},
		Bindings: map[string]pilot.PullIdentity{id: {RepoID: repoID, PRID: pullID}, staleID: {RepoID: repoID, PRID: pullID + 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := pilot.Open(cfg, &forge.Client{BaseURL: github.URL, Token: "fixture-test"}, webhookClients{},
		func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("unexpected sandbox execution")
			return "", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	grant := func(role, name string) string {
		t.Helper()
		token, _, err := e.MintForRepos("check-"+role, role, 1, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	accountHTTP(t, h, "", "sync", payload, 401)
	for _, role := range []string{"viewer", "approver"} {
		accountHTTP(t, h, grant(role, repo), "sync", payload, 403)
	}
	accountHTTP(t, h, grant("operator", "demo/other"), "sync", payload, 403)
	accountHTTP(t, h, fixtureRoot, "sync", "{}", 409)
	accountHTTP(t, h, fixtureRoot, "sync", `{"id":"`+id+`"}`, 409)
	accountHTTP(t, h, fixtureRoot, "sync", `{"id":"`+id+`","check_failed":false}`, 409)
	accountHTTP(t, h, fixtureRoot, "sync", strings.Replace(payload, id, staleID, 1), 409)
	for _, invalid := range []string{"null", "1", `"true"`, `true,"check_failed":false`} {
		accountHTTP(t, h, fixtureRoot, "sync", `{"id":"`+staleID+`","check_failed":`+invalid+`}`, 400)
	}
	if reads.Load() != 0 {
		t.Fatal("unauthorized request reached GitHub")
	}
	operator := grant("operator", repo)
	if result := accountHTTP(t, h, operator, "v1/sync", payload, 200); !strings.Contains(result, "仍开放") {
		t.Fatal(result)
	}
	accountHTTP(t, h, operator, "sync", payload, 409)
	read := func() pilot.Task {
		t.Helper()
		body := accountHTTP(t, h, operator, "tasks/"+id, "", 200)
		var current pilot.Task
		if strings.Contains(body, "900719925474099") || json.Unmarshal([]byte(body), &current) != nil || !current.Archived || current.Cost != 0.42 {
			t.Fatal("invalid or leaky task detail")
		}
		return current
	}
	if current := read(); current.Status != "failed" || current.Error != task.Error || current.Diff != task.Diff {
		t.Fatal("an open or replaced PR changed the task")
	}
	if result := accountHTTP(t, h, fixtureRoot, "sync", payload, 200); !strings.Contains(result, "已关闭") {
		t.Fatal(result)
	}
	if current := read(); current.Status != "closed" || current.Diff != "" || !slices.Equal(current.Files, task.PathInfo.Published) {
		t.Fatal("failed repair presented as published")
	}
	accountHTTP(t, h, operator, "sync", payload, 409)
	if reads.Load() != 3 {
		t.Fatalf("expected exactly three manual detail reads, got %d", reads.Load())
	}
	accountHTTP(t, h, operator, "sync", `{"id":"`+staleID+`"}`, 200)
	if reads.Load() != 4 || !strings.Contains(accountHTTP(t, h, operator, "tasks/"+staleID, "", 200), `"status":"closed"`) {
		t.Fatal("ordinary sync stopped working")
	}
}
