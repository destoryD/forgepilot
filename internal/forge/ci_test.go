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
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, baseSHA)
		case "/repos/a/b/commits/" + baseSHA + "/check-runs":
			fmt.Fprintf(w, `{"check_runs":[{"id":8,"head_sha":%q,"status":"completed","name":"linux-tests","conclusion":"failure","output":{"title":"one test failed"}},{"id":9,"head_sha":%q,"status":"completed","name":"ok-build","conclusion":"success"}]}`, baseSHA, baseSHA)
		case "/repos/a/b/commits/" + baseSHA + "/status":
			fmt.Fprintf(w, `{"sha":%q,"repository":{"full_name":"a/b"},"state":"success","statuses":[{"context":"ci","state":"success"}]}`, baseSHA)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	})
	sha, info, err := client.BaseFailure(t.Context(), "a/b", "main")
	if err != nil || sha != baseSHA || !strings.Contains(info, "linux-tests") || strings.Contains(info, "ok-build") {
		t.Fatal(sha, info, err)
	}
}
