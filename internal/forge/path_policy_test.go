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
			fmt.Fprintf(w, `{"number":9,"state":"open","base":{"repo":{"full_name":"org/repo"},"ref":"main"},"head":{"repo":{"full_name":"org/repo"},"ref":"forgepilot/test","sha":%q}}`, baseSHA)
		case "/repos/org/repo/pulls/9/reviews":
			fmt.Fprintf(w, `[{"id":42,"user":{"login":"reviewer"},"state":"CHANGES_REQUESTED","commit_id":%q}]`, baseSHA)
		case "/repos/org/repo/pulls/9/comments":
			fmt.Fprintf(w, `[{"path":"src/visible.go","body":"allowed","commit_id":%q,"pull_request_review_id":42},{"path":"src/private.go","body":"omitted","commit_id":%q,"pull_request_review_id":42}]`, baseSHA, baseSHA)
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
