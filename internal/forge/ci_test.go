package forge

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBaseFailurePinsCommit(t *testing.T) {
	client := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/a/b/git/ref/heads/main":
			fmt.Fprintf(w, `{"object":{"sha":%q}}`, baseSHA)
		case "/repos/a/b/commits/" + baseSHA + "/check-runs":
			fmt.Fprint(w, `{"check_runs":[{"name":"linux-tests","conclusion":"failure","output":{"title":"one test failed"}},{"name":"ok-build","conclusion":"success"}]}`)
		case "/repos/a/b/commits/" + baseSHA + "/status":
			fmt.Fprint(w, `{"state":"success"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	})
	sha, info, err := client.BaseFailure(t.Context(), "a/b", "main")
	if err != nil || sha != baseSHA || !strings.Contains(info, "linux-tests") || strings.Contains(info, "ok-build") {
		t.Fatal(sha, info, err)
	}
}
