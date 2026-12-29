package pilot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

// The next task is built against the configured base. Merging its prerequisite
// into some other branch must not satisfy that dependency.
func TestAuditRetargetedPRKeepsDependenciesBlocked(t *testing.T) {
	e, f := liveHarness(t)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	plan := goalPlan()
	plan.Steps = []GoalStep{{Title: "parent"}, {Title: "child", DependsOn: []int{1}}}
	if _, _, err := e.CreateGoal(plan); err != nil {
		t.Fatal(err)
	}
	root := e.find(e.GoalBoard().Goals[0].Steps[0].ID)
	if !e.step(t.Context()) || root.Status != "pr_open" || e.step(t.Context()) {
		t.Fatal("prerequisite not established")
	}
	root.Head = strings.Repeat("a", 40)
	e.db.Bindings[root.ID] = PullIdentity{25, 129}
	saved := http.DefaultTransport
	defer func() { http.DefaultTransport = saved }()
	http.DefaultTransport = settingsTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Method != "GET" || r.URL.Path != "/repos/demo/checkout/pulls/9" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return w.Result(), nil
		}
		fmt.Fprintf(w, `{"id":129,"number":9,"state":"closed","merged":true,"closed_at":"2026-01-01T00:00:00Z","merged_at":"2026-01-01T00:00:00Z","merge_commit_sha":%q,"base":{"ref":"staging","sha":%q,"repo":{"id":25,"full_name":"demo/checkout"}},"head":{"ref":%q,"sha":%q,"repo":{"id":25,"full_name":"demo/checkout"}}}`, strings.Repeat("c", 40), strings.Repeat("b", 40), root.Branch, root.Head)
		return w.Result(), nil
	})
	e.forge = &forge.Client{BaseURL: "https://example.invalid", Token: "local-mock"}
	if err := e.SyncPRs(t.Context(), root.ID); err != nil {
		t.Fatal(err)
	}
	e.forge = f
	if e.step(t.Context()) || root.Status == "merged" || len(f.requested) != 1 {
		t.Fatalf("merged into staging counted as merged into %s: parent state %s, drafts=%d", root.Base, root.Status, len(f.requested))
	}
}

func TestAuditMergeIdentity(t *testing.T) {
	for _, field := range []string{"head", "branch", "unknown", "valid"} {
		t.Run(field, func(t *testing.T) {
			e, f := liveHarness(t)
			if !e.step(t.Context()) {
				t.Fatal("no PR")
			}
			job := e.db.Tasks[0]
			result := forge.Status{RepoID: 17, PRID: 123, State: "merged", BaseRef: job.Base, HeadRef: job.Branch, HeadSHA: job.Head}
			switch field {
			case "head":
				result.HeadSHA = "other"
			case "branch":
				result.HeadRef = "other"
			case "unknown":
				result.BaseRef = ""
			}
			f.status = result
			if err := e.SyncPRs(t.Context(), job.ID); err != nil {
				t.Fatal(err)
			}
			if (job.Status == "merged") != (field == "valid") {
				t.Fatalf("merge status %s", job.Status)
			}
		})
	}
}
