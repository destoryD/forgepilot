package pilot

import (
	"encoding/json"
	"forgepilot/internal/forge"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Local regression, no sockets. Uses liveHarness' in-memory model and forge.
// Do not run in parallel because it substitutes the
// default HTTP transport, as in dependencies_audit_test.go.
func TestPublishedPRIdentityAndDependentAdmission(t *testing.T) {
	for _, tc := range []struct{ scenario, want string }{
		{"good_merged", "merged"}, {"good_closed", "closed"}, {"good_failure", "queued"},
		{"closed_without_merged", "pr_open"}, {"closed_null_merged", "pr_open"},
		{"merged_with_null_timestamp", "pr_open"}, {"closed_with_merge_timestamp", "pr_open"},
		{"check_other_sha", "pr_open"}, {"check_no_sha", "pr_open"}, {"check_rerunning", "pr_open"},
		{"status_other_sha", "pr_open"}, {"status_other_repo", "pr_open"},
		{"invalid_review_identity", "pr_open"},
		{"repo_disabled_during_get", "pr_open"},
		{"manual_review_plus_conflict", "failed"}, {"manual_ci_plus_request_changes", "failed"},
		{"merged_while_reading_checks", "merged"}, {"head_moved_while_reading_reviews", "failed"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			e, f := liveHarness(t)
			if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			plan := goalPlan()
			plan.Steps = []GoalStep{{Title: "parent"}, {Title: "child", DependsOn: []int{1}}}
			if _, _, err := e.CreateGoal(plan); err != nil {
				t.Fatal(err)
			}
			steps := e.GoalBoard().Goals[0].Steps
			root, child := e.find(steps[0].ID), e.find(steps[1].ID)
			ctx := t.Context()
			if !e.step(ctx) || root.Status != "pr_open" || e.dependenciesMet(child) {
				t.Fatal("fixture failed")
			}
			sha, other := strings.Repeat("a", 40), strings.Repeat("b", 40)
			root.Head = sha
			const at = "2026-01-02T10:00:00Z"
			type dict = map[string]any
			repo := dict{"id": 17, "full_name": root.Repo}
			head := dict{"ref": root.Branch, "sha": sha, "repo": repo}
			pr := dict{"id": 123, "number": 9, "html_url": root.PR, "state": "open", "merged": false, "mergeable": true, "merged_at": nil, "head": head, "base": dict{"ref": root.Base, "repo": repo, "sha": other}}
			run := dict{"id": 21, "name": "unit", "head_sha": sha, "status": "completed", "conclusion": "success"}
			status := dict{"sha": sha, "repository": repo, "state": "success", "statuses": []dict{}}
			merge := func() {
				pr["state"] = "closed"
				pr["closed_at"] = at
				pr["merged"] = true
				pr["merged_at"] = at
				pr["merge_commit_sha"] = other
			}
			switch tc.scenario {
			case "manual_review_plus_conflict":
				applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","manual_review":true}]}`)
				pr["mergeable"] = false
			case "manual_ci_plus_request_changes":
				applyPolicy(t, e, `{"repo_policies":[{"repo":"demo/checkout","manual_ci":true}]}`)
				run["conclusion"] = "failure"
			case "repo_disabled_during_get":
				run["conclusion"] = "failure"
			case "good_merged":
				merge()
			case "good_closed":
				pr["state"] = "closed"
				pr["closed_at"] = at
			case "closed_without_merged":
				pr["state"] = "closed"
				pr["closed_at"] = at
				delete(pr, "merged")
			case "closed_null_merged":
				pr["state"] = "closed"
				pr["closed_at"] = at
				pr["merged"] = nil
			case "merged_with_null_timestamp":
				merge()
				pr["merged_at"] = nil
			case "closed_with_merge_timestamp":
				pr["state"] = "closed"
				pr["closed_at"] = at
				pr["merged_at"] = at
			case "good_failure", "check_other_sha", "check_no_sha", "check_rerunning", "merged_while_reading_checks":
				run["conclusion"] = "failure"
				if tc.scenario == "check_other_sha" {
					run["head_sha"] = other
				}
				if tc.scenario == "check_no_sha" {
					delete(run, "head_sha")
				}
				if tc.scenario == "check_rerunning" {
					run["status"] = "in_progress"
				}
			case "status_other_sha", "status_other_repo":
				status["state"] = "failure"
				status["statuses"] = []dict{{"context": "ci/test", "state": "failure", "description": "test failed"}}
				if tc.scenario == "status_other_sha" {
					status["sha"] = other
				} else {
					status["repository"] = dict{"full_name": "demo/other"}
				}
			}
			old := http.DefaultTransport
			defer func() { http.DefaultTransport = old }()
			gets := 0
			http.DefaultTransport = settingsTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" || req.URL.Host != "example.invalid" {
					t.Fatalf("non-local mock request %s", req.URL.Path)
				}
				var data any
				switch req.URL.Path {
				case "/repos/demo/checkout/pulls/9":
					gets++
					if tc.scenario == "repo_disabled_during_get" && gets == 1 {
						applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
					}
					data = pr
				case "/repos/demo/checkout/pulls/9/reviews":
					reviews := []dict{}
					if strings.HasPrefix(tc.scenario, "manual_") {
						reviews = []dict{{"state": "CHANGES_REQUESTED", "id": 43, "user": dict{"id": 13, "login": "reviewer"}, "commit_id": sha}}
					}
					if tc.scenario == "invalid_review_identity" {
						reviews = []dict{{"id": 44, "state": "CHANGES_REQUESTED", "commit_id": sha}}
					}
					if tc.scenario == "head_moved_while_reading_reviews" {
						reviews = []dict{{"state": "CHANGES_REQUESTED", "id": 42, "user": dict{"id": 13, "login": "reviewer"}, "commit_id": sha}}
						head["sha"] = other
					}
					data = reviews
				case "/repos/demo/checkout/pulls/9/comments":
					data = []dict{}
				case "/repos/demo/checkout/commits/" + sha + "/check-runs":
					if tc.scenario == "merged_while_reading_checks" {
						merge()
					}
					data = dict{"total_count": 1, "check_runs": []dict{run}}
				case "/repos/demo/checkout/commits/" + sha + "/status":
					data = status
				default:
					t.Fatal(req.URL.Path)
				}
				w := httptest.NewRecorder()
				if err := json.NewEncoder(w).Encode(data); err != nil {
					t.Fatal(err)
				}
				return w.Result(), nil
			})
			e.forge = &forge.Client{BaseURL: "https://example.invalid", Token: "mock"}
			err := e.SyncPRs(ctx, root.ID)
			e.forge = f
			if strings.Contains(tc.scenario, "while_reading") && gets != 2 {
				t.Fatal("missing fresh PR detail")
			}
			if (tc.want == "pr_open") != (err != nil) {
				t.Fatalf("unexpected sync error: %v", err)
			}
			if root.Status != tc.want || e.dependenciesMet(child) != (tc.want == "merged") {
				t.Fatalf("want=%s got=%s childReady=%t prReads=%d err=%v feedback=%q", tc.want, root.Status, e.dependenciesMet(child), gets, err, root.Feedback)
			}
		})
	}
}
