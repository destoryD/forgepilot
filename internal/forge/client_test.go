package forge

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var baseSHA = strings.Repeat("a", 40)

type localTransport http.HandlerFunc

func (h localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h(w, r)
	if r.Body != nil {
		r.Body.Close()
	}
	return w.Result(), nil
}

func fakeGitHub(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := localTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing auth token")
		}
		h(w, r)
	})
	return &Client{transport: s, Token: "test"}
}

func TestSnapshot(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range map[string]string{
		"pkg/main.go": "package main", ".env.production": "hidden", ".github/workflows/a.yml": "skip",
		"../unsafe": "evil", "tmp/link": "skip", "binary": "\x00", "priv": "-----BEGIN RSA PRIVATE KEY-----", "demo/key.pem": "secret", "big": strings.Repeat("a", maxFile+1),
	} {
		header := zip.FileHeader{Name: "org-project-123/" + name}
		if name == "tmp/link" {
			header.SetMode(fs.ModeSymlink | 0777)
		}
		w, err := z.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/a/b/git/ref/heads/main":
			fmt.Fprintf(w, `{"object":{"sha":%q}}`, baseSHA)
		case "/repos/a/b/zipball/" + baseSHA:
			w.Write(b.Bytes())
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})
	snap, err := c.Snapshot(t.Context(), "a/b", "main")
	if err != nil || snap.SHA != baseSHA || len(snap.Files) != 1 || snap.Files["pkg/main.go"] != "package main" {
		t.Fatalf("%+v / %v", snap, err)
	}
}

func TestArchiveRedirect(t *testing.T) {
	for _, host := range []string{"codeload.github.com", "unexpected.example"} {
		t.Run(host, func(t *testing.T) {
			redirected := false
			c := Client{Token: "testing", transport: localTransport(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host == "api.github.com" {
					http.Redirect(w, r, "https://"+host+"/repo/archive?token=signed", http.StatusFound)
					return
				}
				redirected = true
				if r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
					t.Error("leaked credentials to redirect")
				}
				fmt.Fprint(w, "zip")
			})}
			var b []byte
			err := c.api(t.Context(), "GET", "/repos/a/b/zipball/main", nil, &b)
			ok := host == "codeload.github.com"
			if redirected != ok || (err == nil) != ok || ok && string(b) != "zip" {
				t.Fatal(redirected, err)
			}
		})
	}
}

func TestInvalidPathsAndRefs(t *testing.T) {
	for _, p := range []string{"../a", "src\\file", "a/.env", "a/.git/config", ".github/ci", "a/id_ed25519", "a/NUL.txt", "a/file:stream", "a/./foo", "a/foo\n"} {
		if safePath(p) {
			t.Errorf("accepted path %q", p)
		}
	}
	for _, ref := range []string{"", "foo..bar", "foo/.lock", "main?query", "/unsafe", "a/../b"} {
		if validBranch(ref) {
			t.Errorf("accepted branch %q", ref)
		}
	}
}

func TestCredentialsAndIssueFilter(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	s := localTransport(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/app/installations/77/access_tokens":
			calls++
			if r.Method != "POST" {
				t.Error("expected POST")
			}
			split := strings.Split(strings.TrimPrefix(auth, "Bearer "), ".")
			if len(split) != 3 {
				t.Error("not a JWT")
				return
			}
			sig, err := base64.RawURLEncoding.DecodeString(split[2])
			sum := sha256.Sum256([]byte(split[0] + "." + split[1]))
			if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
				t.Error("invalid app signature")
			}
			fmt.Fprintf(w, `{"token":"issued","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case "/repos/a/b/issues":
			if auth != "Bearer issued" || r.URL.Query().Get("labels") != "try me" {
				t.Error("wrong credentials/label")
			}
			fmt.Fprint(w, `[
    {"number":1,"state":"open","title":"first","labels":[{"name":"try me"}]},
    {"number":2,"state":"open","pull_request":{},"labels":[{"name":"try me"}]},
    {"number":3,"state":"open","labels":[{"name":"other"}]},
    {"number":4,"state":"closed","labels":[{"name":"try me"}]}]`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	c := Client{transport: s, AppID: "9", InstallationID: "77", PrivateKey: string(pemKey)}
	if err := c.CheckInstallation(); err != nil || calls != 0 || c.cached != "" {
		t.Fatal("preflight must validate signing without requesting an installation token")
	}
	for _, id := range []string{"", "0", "00", " -7", "7/7"} {
		bad := &Client{transport: s, AppID: c.AppID, InstallationID: id, PrivateKey: c.PrivateKey}
		if bad.CheckInstallation() == nil || calls != 0 {
			t.Fatal("invalid local installation ID accepted")
		}
	}
	for range 2 {
		items, err := c.Issues(t.Context(), "a/b", "try me")
		if err != nil || len(items) != 1 || items[0].Title != "first" {
			t.Fatalf("items=%+v err=%v", items, err)
		}
	}
	if calls != 1 {
		t.Error("token was not cached")
	}
}

func TestStatus(t *testing.T) {
	for _, want := range []string{"merged", "closed", "conflict", "changes_requested", "failed", "open", "legacy"} {
		t.Run(want, func(t *testing.T) {
			c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/a/b/pulls/1":
					state := "open"
					if want == "closed" || want == "merged" {
						state = "closed"
					}
					times := ""
					if state == "closed" {
						times = `,"closed_at":"2026-10-05T11:00:00Z"`
					}
					if want == "merged" {
						times += `,"merged_at":"2026-10-05T11:00:00Z","merge_commit_sha":"` + strings.Repeat("c", 40) + `"`
					}
					fmt.Fprintf(w, `{"id":15,"number":1,"state":%q,"base":{"ref":"main","sha":%q,"repo":{"id":4,"full_name":"a/b"}},"head":{"ref":"feature","repo":{"id":4,"full_name":"a/b"},"sha":%q},"merged":%v,"mergeable":%v%s}`, state, strings.Repeat("b", 40), baseSHA, want == "merged", want != "conflict", times)
				case "/repos/a/b/pulls/1/reviews":
					if want == "changes_requested" {
						fmt.Fprintf(w, `[{"id":22,"user":{"id":3},"state":"CHANGES_REQUESTED","commit_id":%q,"body":"fix this"}]`, baseSHA)
					} else {
						fmt.Fprintf(w, `[{"id":1,"user":{"id":2},"state":"CHANGES_REQUESTED","commit_id":%q},{"id":2,"user":{"id":3},"state":"CHANGES_REQUESTED","commit_id":%q},{"id":3,"user":{"id":3},"state":"APPROVED","commit_id":%q}]`, strings.Repeat("c", 40), baseSHA, baseSHA)
					}
				case "/repos/a/b/pulls/1/comments":
					fmt.Fprintf(w, `[{"id":1,"user":{"id":3},"path":"src/test.go","commit_id":%q,"pull_request_review_id":22,"body":"too slow"}]`, baseSHA)
				case "/repos/a/b/commits/" + baseSHA + "/check-runs":
					if want == "failed" {
						fmt.Fprintf(w, `{"check_runs":[{"id":3,"head_sha":%q,"status":"completed","name":"CI","conclusion":"failure","output":{"summary":"expected 9"}}]}`, baseSHA)
					} else {
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
					}
				case "/repos/a/b/commits/" + baseSHA + "/status":
					if want == "legacy" {
						fmt.Fprintf(w, `{"sha":%q,"repository":{"full_name":"a/b"},"state":"failure","statuses":[{"state":"error","context":"ci","description":"lint"}]}`, baseSHA)
					} else {
						fmt.Fprintf(w, `{"sha":%q,"repository":{"full_name":"a/b"},"state":"pending","statuses":[]}`, baseSHA)
					}
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
				}
			})
			s, err := c.Status(t.Context(), "a/b", 1)
			expected := want
			if want == "legacy" {
				expected = "failed"
			}
			if err != nil || s.State != expected || s.HeadSHA != baseSHA || s.BaseRef != "main" || s.HeadRef != "feature" {
				t.Fatal(s, err)
			}
			snippet := map[string]string{"legacy": "lint", "changes_requested": "too slow", "failed": "expected 9"}[want]
			if !strings.Contains(s.Feedback, snippet) {
				t.Error("missing feedback", s)
			}
		})
	}
}

func TestPublicationLifecycle(t *testing.T) {
	tree := strings.Repeat("b", 40)
	first := strings.Repeat("c", 40)
	oldTree := strings.Repeat("d", 40)
	corrected := strings.Repeat("e", 40)
	newTree := strings.Repeat("f", 40)
	const branch = "forgepilot/one"
	var head string
	var creates, commits, updates int
	state := "open"
	simulateLostResponse := true
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		pr := func() string {
			return fmt.Sprintf(`{"state":%q,"number":77,"html_url":"https://example.com/77","base":{"ref":"main"},"head":{"repo":{"full_name":"a/b"},"ref":"forgepilot/one","sha":%q}}`, state, head)
		}
		key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/repos/a/b/")
		switch key {
		case "GET pulls":
			if r.URL.Query().Get("head") != "a:"+branch || r.URL.Query().Get("state") != "all" {
				t.Error("invalid pull filter")
			}
			if creates == 0 {
				fmt.Fprint(w, `[]`)
			} else {
				fmt.Fprintf(w, "[%s]", pr())
			}
		case "GET git/ref/heads/" + branch:
			if head == "" {
				w.WriteHeader(404)
			} else {
				fmt.Fprintf(w, `{"object":{"sha":%q}}`, head)
			}
		case "GET git/ref/heads/main":
			fmt.Fprintf(w, `{"object":{"sha":%q}}`, baseSHA)
		case "GET git/commits/" + baseSHA:
			fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q}}`, baseSHA, tree)
		case "GET git/commits/" + first:
			fmt.Fprintf(w, `{"sha":%q,"message":"Title\n\nForgePilot-Branch: forgepilot/one","tree":{"sha":%q},"parents":[{"sha":%q}]}`, first, oldTree, baseSHA)
		case "GET git/commits/" + corrected:
			fmt.Fprintf(w, `{"sha":%q,"message":"manual","tree":{"sha":%q}}`, corrected, newTree)
		case "GET git/trees/" + tree:
			fmt.Fprint(w, `{"tree":[{"path":"run.sh","mode":"100755","sha":"e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"},{"path":"link","mode":"120000"}]}`)
		case "POST git/trees":
			var req struct {
				Tree []struct{ Mode, Content string }
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Tree) != 1 || req.Tree[0].Mode != "100755" {
				t.Error("did not preserve executable mode")
				return
			}
			sha := oldTree
			if req.Tree[0].Content == "new" {
				sha = newTree
			}
			fmt.Fprintf(w, `{"sha":%q}`, sha)
		case "POST git/commits":
			commits++
			var req struct{ Parents []string }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("invalid create commit")
			}
			sha := first
			if commits == 2 {
				sha = corrected
				if len(req.Parents) != 2 || req.Parents[0] != first || req.Parents[1] != baseSHA {
					t.Errorf("bad merge parents %v", req.Parents)
				}
			}
			fmt.Fprintf(w, `{"sha":%q}`, sha)
		case "POST git/refs":
			if head != "" {
				t.Error("duplicate branch")
			}
			head = first
		case "POST pulls":
			if simulateLostResponse {
				simulateLostResponse = false
				w.WriteHeader(503)
				return
			}
			var req struct {
				Draft bool
				Head  string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Draft || req.Head != branch {
				t.Error("incorrect PR parameters")
			}
			creates++
			fmt.Fprint(w, pr())
		case "PATCH git/refs/heads/" + branch:
			var req struct {
				Force bool
				SHA   string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Force || req.SHA != corrected {
				t.Error("incorrect ref update")
			}
			head = corrected
			updates++
		case "PATCH pulls/77":
			fmt.Fprint(w, pr())
		default:
			t.Errorf("unexpected request %q", key)
			w.WriteHeader(404)
		}
	})
	p := Publication{Repo: "a/b", Title: "Title", Branch: branch, Base: "main", BaseSHA: baseSHA, Changes: map[string]string{"link/file": "unsafe"}}
	ctx := context.Background()
	if _, err := c.Publish(ctx, p); err == nil {
		t.Fatal("symlink accepted")
	}
	p.Changes = map[string]string{"run.sh": "first"}
	if _, err := c.Publish(ctx, p); err == nil {
		t.Fatal("would overwrite a file excluded from the snapshot")
	}
	p.Original = map[string]string{"run.sh": ""}
	if _, err := c.Publish(ctx, p); err == nil {
		t.Fatal("expected interrupted publication")
	}
	for range 2 {
		pull, err := c.Publish(ctx, p)
		if err != nil || pull.Number != 77 || pull.HeadSHA != first {
			t.Fatal(pull, err)
		}
	}
	p.ExpectedHead = first
	p.Changes["run.sh"] = "new"
	pull, err := c.Publish(ctx, p)
	if err != nil || pull.Number != 77 || pull.HeadSHA != corrected {
		t.Fatal(pull, err)
	}
	if _, err := c.Publish(ctx, p); err == nil {
		t.Error("external edit was overwritten")
	}
	state = "closed"
	if _, err := c.Publish(ctx, p); err == nil {
		t.Error("closed PR reopened")
	}
	if creates != 1 || commits != 2 || updates != 1 {
		t.Fatal(creates, commits, updates)
	}
}
