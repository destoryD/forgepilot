package pilot

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// Keep the in-memory model, snapshot and CI fixtures, but send both the
// Issue checks and the publication through the same real client. Derive
// the timeout from the worker's context to preserve its per-write guards.
type tcpPublisher struct {
	*recorder
	client *forge.Client
}

func (f tcpPublisher) Snapshot(ctx context.Context, repo, branch string) (forge.Snapshot, error) {
	snap, err := f.recorder.Snapshot(ctx, repo, branch)
	snap.SHA = strings.Repeat("a", 40)
	return snap, err
}

func (f tcpPublisher) CheckIssue(ctx context.Context, repo, label string, number int) (forge.Issue, error) {
	return f.client.CheckIssue(ctx, repo, label, number)
}

func (f tcpPublisher) PublishTracked(ctx context.Context, p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	return f.client.PublishTracked(ctx, p, q, save)
}

// The whole control path runs with a real forge.Client, a local TCP listener,
// a real file-backed journal and the deterministic model/runner fixtures.
// The server checks the disk contents at the instant each write arrives.
func TestLostResponseGitHubPublication(t *testing.T) {
	if os.Getenv("FORGEPILOT_TEST_LOOPBACK") != "1" {
		t.Skip("requires a loopback listener, exercised by CI on both platforms")
	}
	for _, outcome := range []string{"merged", "missing", "other-author", "withdraw-before-ref", "withdraw-before-pull", "lost-ref", "patch"} {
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
			var withdrawn bool
			var checks int
			repair := outcome == "patch"
			refOp, pullOp, seal, prs := "POST /git/refs", "POST /pulls", "create", 1
			prior := strings.Repeat("f", 40)
			parents, parentRows := []string{base}, []obj{{"sha": base}}
			if repair {
				refOp, pullOp, seal, prs = "PATCH /git/refs/heads/"+branch, "PATCH /pulls/19", "patch", 0
				parents, parentRows = []string{prior, base}, []obj{{"sha": prior}, {"sha": base}}
				ref = prior
				job.Number, job.Head, job.PR = 19, prior, "https://github.com/demo/checkout/pull/19"
				job.Feedback = "failed: CI"
				e.db.Bindings[id] = PullIdentity{42, 1234}
				f.status = taskSignal(job, "failed", "CI")
				f.status.RepoID, f.status.PRID, f.status.BaseSHA = 42, 1234, base
			}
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
				case "GET /issues/9":
					if message != "" {
						// The two mutating stages must still have a reversible
						// PR checkpoint. A sealed create/patch needs no Issue.
						durable("ref")
						checks++
					}
					labels := []obj{{"name": "forgepilot"}}
					if withdrawn {
						labels = []obj{}
					}
					emit(obj{"number": 9, "state": "open", "labels": labels, "title": "fix y", "body": "expected behavior"})
				case "GET /user":
					emit(obj{"id": 23, "login": "owner", "type": "User"})
				case "GET ":
					emit(repo)
				case "GET /git/commits/" + base:
					emit(obj{"sha": base, "tree": obj{"sha": baseTree}})
				case "GET /git/commits/" + prior:
					emit(obj{"sha": prior, "tree": obj{"sha": baseTree}, "message": "original\n\nForgePilot-Branch: " + branch})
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
					if json.NewDecoder(r.Body).Decode(&in) != nil || in.Tree != tree || !slices.Equal(in.Parents, parents) {
						t.Error("wrong commit")
					}
					message = in.Message
					withdrawn = outcome == "withdraw-before-ref"
					emit(obj{"sha": head})
				case "GET /git/commits/" + head:
					emit(obj{"sha": head, "message": message, "tree": obj{"sha": tree}, "parents": parentRows})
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
				case refOp:
					q := durable("ref")
					var in struct {
						Ref, SHA string
						Force    *bool
					}
					if json.NewDecoder(r.Body).Decode(&in) != nil || withdrawn || in.SHA != q.HeadSHA || q.Marker != "" ||
						!repair && (in.Ref != "refs/heads/"+branch || ref != "") || repair && (in.Force == nil || *in.Force || ref != prior) {
						t.Error("unexpected ref")
					}
					ref = in.SHA
					withdrawn = outcome == "withdraw-before-pull" || outcome == "lost-ref" || repair
					if outcome == "lost-ref" {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(201)
				case pullOp:
					q := durable(seal)
					var in struct {
						Body, Head, Base string
						Draft            bool
					}
					if json.NewDecoder(r.Body).Decode(&in) != nil || withdrawn || len(q.Marker) != 64 || !strings.Contains(in.Body, q.Marker) ||
						!repair && (!in.Draft || in.Base != "main" || in.Head != branch) ||
						repair && (q.PRID != 1234 || !strings.Contains(in.Body, "Maintainer notes") || in.Head != "" || in.Base != "") {
						t.Error("unexpected draft request")
					}
					body = in.Body
					withdrawn = true
					ref = "" // Auto-delete branch following merge.
					// Leave the client with no response, even though GitHub
					// may have accepted the request and the PR may be merged.
					panic(http.ErrAbortHandler)
				case "GET /pulls", "GET /pulls/19":
					if body == "" && !repair || outcome == "missing" {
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
					if body == "" {
						pr["state"], pr["body"], pr["head"] = "open", "Maintainer notes", obj{"ref": branch, "repo": repo, "sha": ref}
						pr["closed_at"], pr["merged_at"], pr["merge_commit_sha"] = nil, nil, nil
					}
					if key == "GET /pulls" {
						emit([]obj{pr})
						return
					}
					pr["merged"] = body != ""
					emit(pr)
				default:
					t.Errorf("unhandled request %q", key)
					http.Error(w, "", 400)
				}
			}))
			defer server.Close()
			link := func() Forge {
				return tcpPublisher{recorder: f, client: &forge.Client{BaseURL: server.URL, Token: "fixture"}}
			}
			e.forge = link()
			applyPolicy(t, e, `{"require_approval":true}`)
			if !e.step(t.Context()) || job.Status != "awaiting_approval" || e.Decide(id, job.ApprovalID, "approve", "") != nil {
				t.Fatal("publication not approved", job.Status, job.Error, job.Feedback)
			}
			cost, calls, journal := job.Cost, len(job.Calls), job.JournalDigest
			if !e.step(t.Context()) || cost <= 0 || calls != 2 {
				t.Fatal("publication did not start or wrong model costs")
			}
			wantChecks := 2
			if strings.HasPrefix(outcome, "withdraw-") || outcome == "lost-ref" || repair {
				// A lost ref reply causes ordinary backoff. The operator
				// removes the Issue label before this recovery attempt.
				if outcome == "lost-ref" {
					if e.db.Proofs[id].Stage != "ref" || job.Status != "queued" {
						t.Fatal("ref reply was not interrupted", job.Status, job.Error)
					}
					e = reopenPublication(t, e, link(), f)
					job = e.find(id)
					job.Next = time.Time{}
					if !e.step(t.Context()) {
						t.Fatal("ref recovery did not run")
					}
				}
				proof := e.db.Proofs[id]
				wantRefs := 1
				if outcome == "withdraw-before-ref" {
					wantRefs, wantChecks = 0, 1
				}
				for attempt := range 2 {
					if job.Status != "failed" || proof.Stage != "ref" || proof.HeadSHA != head || proof.Marker != "" ||
						proof.Digest != journal || job.JournalDigest != journal || job.ApprovalID != "" ||
						job.Cost != cost || e.db.Spent != cost || len(job.Calls) != calls || e.db.PRs != prs || e.step(t.Context()) {
						t.Fatal("withdrawal lost the ref journal or retried automatically", job.Status, job.Error)
					}
					publicationSnapshot(t, e, id, proof)
					mu.Lock()
					if !withdrawn || checks != wantChecks || writes[refOp] != wantRefs || writes[pullOp] != 0 {
						t.Errorf("attempt %d: %d Issue checks, writes %v", attempt, checks, writes)
					}
					if attempt == 1 {
						withdrawn = false
					}
					mu.Unlock()
					e = reopenPublication(t, e, link(), f)
					job = e.find(id)
					if e.db.Proofs[id] != proof || e.Action(id, "retry") != nil || !e.step(t.Context()) {
						t.Fatal("could not retry with the original checkpoint")
					}
					wantChecks++
				}
				// On the authorized retry, only an absent ref needs a
				// separate write in addition to the pull request.
				if wantRefs == 0 {
					wantChecks++
				}
			}
			if e.db.Proofs[id].Stage != seal || job.Status != "queued" {
				t.Fatalf("response not interrupted %s %s %s", job.Status, job.Error, job.Feedback)
			}
			publicationSnapshot(t, e, id, e.db.Proofs[id])
			// The Issue loses its label again after GitHub accepts the
			// request. A sealed checkpoint must only read back the receipt.
			x := reopenPublication(t, e, link(), f)
			cur := x.find(id)
			cur.Next = time.Time{}
			if !x.step(t.Context()) {
				t.Fatal("did not resume")
			}
			if outcome != "missing" && outcome != "other-author" {
				if cur.Status != "merged" || cur.Number != 19 || cur.Head != head || len(x.db.Proofs)+len(x.db.Pending) != 0 {
					t.Fatalf("not reconciled %s %s", cur.Status, cur.Error)
				}
			} else {
				if cur.Status != "failed" || cur.Number != 0 || x.db.Proofs[id].Stage != "create" || x.Action(id, "retry") != nil || !x.step(t.Context()) || cur.Status != "failed" {
					t.Fatal("wrong confirmation or retry")
				}
			}
			if len(f.requested) != 1 || x.db.PRs != prs || cur.Cost != cost || x.db.Spent != cost || len(cur.Calls) != calls || x.validateState() != nil {
				t.Fatal("incorrect counts or invalid state")
			}
			mu.Lock()
			defer mu.Unlock()
			if checks != wantChecks || len(writes) != 4 || writes["POST /git/trees"] != 1 || writes["POST /git/commits"] != 1 || writes[refOp] != 1 || writes[pullOp] != 1 {
				t.Fatal("unexpected Issue checks or writes", checks, writes)
			}
		})
	}
}
