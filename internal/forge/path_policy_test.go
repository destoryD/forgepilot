package forge

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPathPolicyInlineFeedback(t *testing.T) {
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/repo/pulls/9":
			fmt.Fprintf(w, `{"id":27,"number":9,"state":"open","merged":false,"mergeable":true,"base":{"repo":{"id":3,"full_name":"org/repo"},"ref":"main","sha":%q},"head":{"repo":{"id":3,"full_name":"org/repo"},"ref":"forgepilot/test","sha":%q}}`, strings.Repeat("b", 40), baseSHA)
		case "/repos/org/repo/pulls/9/reviews":
			fmt.Fprintf(w, `[{"id":42,"user":{"id":33,"login":"reviewer"},"state":"CHANGES_REQUESTED","commit_id":%q}]`, baseSHA)
		case "/repos/org/repo/pulls/9/comments":
			fmt.Fprintf(w, `[{"id":12,"user":{"id":33},"path":"src/visible.go","body":"allowed","commit_id":%q,"pull_request_review_id":42},{"id":13,"user":{"id":33},"path":"src/private.go","body":"omitted","commit_id":%q,"pull_request_review_id":42}]`, baseSHA, baseSHA)
		case "/repos/org/repo/commits/" + baseSHA + "/check-runs":
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
		case "/repos/org/repo/commits/" + baseSHA + "/status":
			fmt.Fprintf(w, `{"sha":%q,"state":"pending","repository":{"full_name":"org/repo"},"statuses":[]}`, baseSHA)
		default:
			t.Fatal(r.URL.Path)
		}
	})
	for _, show := range []bool{true, false} {
		status, err := c.StatusForPaths(t.Context(), "org/repo", 9, func(p string) bool { return show && p == "src/visible.go" })
		if err != nil || status.State != "changes_requested" || strings.Contains(status.Feedback, "private.go") || strings.Contains(status.Feedback, "omitted") || strings.Contains(status.Feedback, "allowed") != show {
			t.Fatal("invalid review result", status, err)
		}
	}
}
