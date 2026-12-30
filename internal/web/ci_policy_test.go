package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
	"forgepilot/internal/testhttp"
)

// A failed check may have an annotations count but no text in the checks
// response. The PR synchronizer must decide from the data actually read.
func TestUnexplainedCISyncHTTP(t *testing.T) {
	const id, repo = "abcdef0123456789", "demo/checkout"
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, conclusion, summary, policy, want string
	}{
		{"default", "failure", "", "{}", "queued"},
		{"global", "failure", "", `{"workflow":{"manual_unexplained_ci":true}}`, "failed"},
		{"repository", "startup_failure", "setup", `{"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":true}]}`, "failed"},
		{"diagnostic", "failure", "expected blue", `{"workflow":{"manual_unexplained_ci":true}}`, "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			gh := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected %s", r.Method)
					w.WriteHeader(405)
					return
				}
				switch r.URL.Path {
				case "/repos/demo/checkout/pulls/9":
					fmt.Fprintf(w, `{"id":7,"number":9,"state":"open","merged":false,"mergeable":true,
					 "head":{"ref":"forgepilot/%s","sha":"%s","repo":{"id":6,"full_name":"demo/checkout"}},
					 "base":{"ref":"main","sha":"%s","repo":{"id":6,"full_name":"demo/checkout"}}}`, id, head, base)
				case "/repos/demo/checkout/pulls/9/reviews":
					fmt.Fprint(w, "[]")
				case "/repos/demo/checkout/commits/" + head + "/check-runs":
					reads.Add(1)
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":51,"head_sha":%q,"name":"dashboard","status":"completed","conclusion":%q,"output":{"title":null,"summary":%q,"annotations_count":1}}]}`, head, tc.conclusion, tc.summary)
				case "/repos/demo/checkout/commits/" + head + "/status":
					fmt.Fprintf(w, `{"state":"pending","sha":%q,"repository":{"id":6,"full_name":"demo/checkout"},"total_count":0,"statuses":[]}`, head)
				default:
					t.Errorf("unexpected GitHub request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			old := http.DefaultTransport
			http.DefaultTransport = gh.Client.Transport
			defer func() { http.DefaultTransport = old }()
			cfg := pilot.Defaults()
			cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/v1"
			cfg.InputPrice, cfg.OutputPrice = 1, 1
			cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
			job := &pilot.Task{ID: id, Key: id, Source: "manual", Repo: repo, Base: "main", Branch: "forgepilot/" + id, Head: head,
				Number: 9, PR: "https://github.com/demo/checkout/pull/9", Status: "pr_open", Cost: 0.25, Attempt: 1, Max: 3, Files: []string{"src/a"}}
			raw, err := json.Marshal(pilot.State{Mode: "live", Paused: true, Schema: 10, Tasks: []*pilot.Task{job}, Bindings: map[string]pilot.PullIdentity{id: {RepoID: 6, PRID: 7}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			open := func() *pilot.Engine {
				eng, err := pilot.Open(cfg, &forge.Client{BaseURL: gh.URL, Token: "fixture-test"}, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
					t.Fatal("unexpected sandbox execution")
					return "", nil
				})
				if err != nil {
					t.Fatal(err)
				}
				return eng
			}
			func() {
				e := open()
				defer e.Close()
				h := Handler(e, fixtureRoot)
				if tc.policy != "{}" {
					accountHTTP(t, h, fixtureRoot, "v1/settings", fmt.Sprintf(`{"revision":%q,"values":%s}`, e.Settings(true).Revision, tc.policy), 200)
				}
				accountHTTP(t, h, fixtureRoot, "v1/sync", `{"id":"`+id+`"}`, 200)
			}()
			e := open()
			defer e.Close()
			var got pilot.Task
			body := accountHTTP(t, Handler(e, fixtureRoot), fixtureRoot, "v1/tasks/"+id, "", 200)
			if err := json.Unmarshal([]byte(body), &got); err != nil || reads.Load() != 2 || got.Status != tc.want || got.Cost != job.Cost || got.Attempt != job.Attempt || got.PR != job.PR ||
				strings.Contains(got.Error, "缺少可用诊断") != (tc.want == "failed") {
				t.Fatalf("after restart got %s: %s, reads %d, error %v", got.Status, got.Error, reads.Load(), err)
			}
		})
	}
}

func TestUnexplainedCISettingsHTTP(t *testing.T) {
	const admin = "ci-policy-admin"
	const key = "manual_unexplained_ci"
	const repo = "demo/checkout"
	e, h, logs := accountServer(t, admin)
	read := func() pilot.SettingsView {
		t.Helper()
		var v pilot.SettingsView
		if err := json.Unmarshal([]byte(accountHTTP(t, h, admin, "v1/settings", "", 200)), &v); err != nil || v.Revision == "" {
			t.Fatalf("settings: %v", err)
		}
		return v
	}
	base := read()
	patch := func(rev, values string) string {
		return fmt.Sprintf(`{"revision":%q,"values":%s}`, rev, values)
	}
	global := `{"workflow":{"manual_unexplained_ci":true},"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":false}]}`
	perRepo := `{"workflow":{"manual_unexplained_ci":false},"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":true}]}`
	for _, role := range []string{"viewer", "operator", "approver"} {
		token, _, err := e.MintForRepos("reader", role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		accountHTTP(t, h, token, "v1/settings", patch(base.Revision, global), 403)
	}
	for _, values := range []string{global, perRepo} {
		for _, invalid := range []string{"null", `"true"`, "1", "{}"} {
			accountHTTP(t, h, admin, "v1/settings", patch(base.Revision, strings.Replace(values, ":true", ":"+invalid, 1)), 409)
		}
		var trial pilot.WorkflowPreview
		body := fmt.Sprintf(`{"source":"manual","repo":%q,"revision":%q,"values":%s}`, repo, base.Revision, values)
		if err := json.Unmarshal([]byte(accountHTTP(t, h, admin, "v1/workflows/preview", body, 200)), &trial); err != nil || !trial.Policy.ManualUnexplainedCI || trial.Policy.ManualCI {
			t.Fatalf("unexpected trial policy: %+v (%v)", trial.Policy, err)
		}
	}
	if read().Revision != base.Revision {
		t.Fatal("trial or invalid request changed configuration")
	}
	verify := func(wantGlobal bool) pilot.SettingsView {
		t.Helper()
		v := read()
		c := v.Config
		if c.Workflow == nil || c.Workflow.ManualCI || c.Workflow.ManualUnexplainedCI != wantGlobal ||
			len(c.RepoPolicies) != 1 || c.RepoPolicies[0].Repo != repo || c.RepoPolicies[0].ManualCI ||
			c.RepoPolicies[0].ManualUnexplainedCI == wantGlobal {
			t.Fatalf("workflow or repository flag changed for global=%t", wantGlobal)
		}
		return v
	}
	accountHTTP(t, h, admin, "v1/settings", patch(base.Revision, global), 200)
	v := verify(true)
	accountHTTP(t, h, admin, "v1/settings", patch(base.Revision, perRepo), 409)
	accountHTTP(t, h, admin, "v1/settings", patch(v.Revision, perRepo), 200)
	next := verify(false)
	var preview pilot.VersionPreview
	raw := accountHTTP(t, h, admin, "v1/settings/versions/"+v.Revision, "", 200)
	if err := json.Unmarshal([]byte(raw), &preview); err != nil || preview.Revision != next.Revision ||
		!strings.Contains(string(preview.Changes["workflow"]), `"manual_unexplained_ci":true`) ||
		strings.Contains(string(preview.Changes["repo_policies"]), key) {
		t.Fatal("wrong rollback preview", err)
	}
	accountHTTP(t, h, admin, "v1/settings", fmt.Sprintf(`{"revision":%q,"rollback":%q}`, next.Revision, v.Revision), 200)
	if verify(true).Revision == v.Revision {
		t.Fatal("rollback reused revision")
	}
	if strings.Contains(accountHTTP(t, h, admin, "v1/state?view=summary", "", 200), key) || strings.Contains(logs.String(), key) {
		t.Fatal("settings exposed outside administrator view")
	}
}
