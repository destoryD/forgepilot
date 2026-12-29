package pilot

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// The whole control path runs with a real forge.Client, a local TCP listener,
// a real file-backed journal and the deterministic model/runner fixtures.
// The server checks the disk contents at the instant each write arrives.
func TestLostResponseGitHubPublication(t *testing.T) {
	if os.Getenv("FORGEPILOT_TEST_LOOPBACK") != "1" {
		t.Skip("requires a loopback listener, exercised by CI on both platforms")
	}
	for _, outcome := range []string{"merged", "missing", "other-author"} {
		t.Run(outcome, func(t *testing.T) {
			e, f := liveHarness(t)
			job := e.db.Tasks[0]
			id, branch, path := job.ID, job.Branch, e.path
			const root = "/repos/demo/checkout"
			type obj = map[string]any
			base, baseTree, head, tree := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
			repo := obj{"id": 42, "full_name": "demo/checkout"}
			var mu sync.Mutex
			var ref, message, body string
			writes := map[string]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected credential")
					http.Error(w, "", 401)
					return
				}
				key := r.Method + " " + strings.TrimPrefix(r.URL.Path, root)
				if r.Method != "GET" {
					writes[key]++
				}
				emit := func(v any) {
					if err := json.NewEncoder(w).Encode(v); err != nil {
						t.Error(err)
					}
				}
				durable := func(stage string) forge.PublicationProof {
					var s State
					raw, err := os.ReadFile(path)
					if err != nil || !decodeStoredState(raw, &s) || s.Proofs[id].Stage != stage || s.Proofs[id].Digest != digest(s.Pending[id]) || s.Tasks[0].Status != "publishing" {
						t.Error("missing durable progress before write", key)
					}
					return s.Proofs[id]
				}
				switch key {
				case "GET /user":
					emit(obj{"id": 23, "login": "owner", "type": "User"})
				case "GET ":
					emit(repo)
				case "GET /git/commits/" + base:
					emit(obj{"sha": base, "tree": obj{"sha": baseTree}})
				case "GET /git/trees/" + baseTree:
					blob := fmt.Sprintf("%x", sha1.Sum([]byte("blob 3\x00old")))
					emit(obj{"sha": baseTree, "tree": []obj{{"sha": blob, "mode": "100644", "path": "src/y"}}})
				case "POST /git/trees":
					durable("ready")
					emit(obj{"sha": tree})
				case "POST /git/commits":
					durable("ready")
					var in struct {
						Message, Tree string
						Parents       []string
					}
					if json.NewDecoder(r.Body).Decode(&in) != nil || in.Tree != tree || len(in.Parents) != 1 || in.Parents[0] != base {
						t.Error("wrong commit")
					}
					message = in.Message
					emit(obj{"sha": head})
				case "GET /git/commits/" + head:
					emit(obj{"sha": head, "message": message, "tree": obj{"sha": tree}, "parents": []obj{{"sha": base}}})
				case "GET /git/ref/heads/main", "GET /git/ref/heads/" + branch:
					name, sha := branch, ref
					if strings.HasSuffix(key, "/main") {
						name, sha = "main", base
					}
					if sha == "" {
						w.WriteHeader(404)
						return
					}
					emit(obj{"ref": "refs/heads/" + name, "object": obj{"sha": sha, "type": "commit"}})
				case "POST /git/refs":
					q := durable("ref")
					var in struct{ Ref, SHA string }
					if json.NewDecoder(r.Body).Decode(&in) != nil || in.SHA != q.HeadSHA || in.Ref != "refs/heads/"+branch || q.Marker != "" {
						t.Error("unexpected ref")
					}
					ref = in.SHA
					w.WriteHeader(201)
				case "POST /pulls":
					q := durable("create")
					var in struct {
						Body, Head, Base string
						Draft            bool
					}
					if json.NewDecoder(r.Body).Decode(&in) != nil || len(q.Marker) != 64 || !strings.Contains(in.Body, q.Marker) || !in.Draft || in.Base != "main" || in.Head != branch {
						t.Error("unexpected draft request")
					}
					body = in.Body
					ref = "" // Auto-delete branch following merge.
					// Leave the client with no response, even though GitHub
					// may have accepted the request and the PR may be merged.
					panic(http.ErrAbortHandler)
				case "GET /pulls", "GET /pulls/19":
					if body == "" || outcome == "missing" {
						emit([]any{})
						return
					}
					author := 23
					if outcome == "other-author" {
						author++
					}
					pr := obj{"id": 1234, "number": 19, "html_url": "https://" + r.Host + "/demo/checkout/pull/19",
						"user": obj{"id": author, "type": "User"}, "state": "closed", "body": body, "draft": false,
						"base": obj{"ref": "main", "repo": repo, "sha": base}, "head": obj{"ref": branch, "repo": repo, "sha": head},
						"merged_at": "2026-11-02T19:20:00Z", "closed_at": "2026-11-02T19:20:00Z", "merge_commit_sha": strings.Repeat("e", 40)}
					if key == "GET /pulls" {
						emit([]obj{pr})
						return
					}
					pr["merged"] = true
					emit(pr)
				default:
					t.Errorf("unhandled request %q", key)
					http.Error(w, "", 400)
				}
			}))
			defer server.Close()
			link := func() *scriptedPublisher {
				client := &forge.Client{BaseURL: server.URL, Token: "fixture"}
				return &scriptedPublisher{recorder: f, publish: func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
					ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
					defer cancel()
					return client.PublishTracked(ctx, p, q, save)
				}}
			}
			e.forge = link()
			applyPolicy(t, e, `{"require_approval":true}`)
			if !e.step(t.Context()) || job.Status != "awaiting_approval" || e.Decide(id, job.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || e.db.Proofs[id].Stage != "create" || job.Status != "queued" {
				t.Fatalf("response not interrupted %s %s %s", job.Status, job.Error, job.Feedback)
			}
			x := reopenPublication(t, e, link(), f)
			cur := x.find(id)
			cur.Next = time.Time{}
			if !x.step(t.Context()) {
				t.Fatal("did not resume")
			}
			if outcome == "merged" {
				if cur.Status != "merged" || cur.Number != 19 || cur.Head != head || len(x.db.Proofs)+len(x.db.Pending) != 0 {
					t.Fatalf("not reconciled %s %s", cur.Status, cur.Error)
				}
			} else {
				if cur.Status != "failed" || cur.Number != 0 || x.db.Proofs[id].Stage != "create" || x.Action(id, "retry") != nil || !x.step(t.Context()) || cur.Status != "failed" {
					t.Fatal("wrong confirmation or retry")
				}
			}
			if len(f.requested) != 1 || x.db.PRs != 1 || x.validateState() != nil {
				t.Fatal("incorrect counts or invalid state")
			}
			mu.Lock()
			defer mu.Unlock()
			if len(writes) != 4 || writes["POST /git/trees"] != 1 || writes["POST /git/commits"] != 1 || writes["POST /git/refs"] != 1 || writes["POST /pulls"] != 1 {
				t.Fatal("unexpected write(s)", writes)
			}
		})
	}
}
