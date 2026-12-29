package forge

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Extend the original stateful double with the independent ownership fields
// GitHub supplies on the list, detail, reference and identity endpoints.
type trackedRemote struct {
	*publicationServer
	proof                    PublicationProof
	ops                      []string
	authorID, repoID, pullID int64
	prSHA                    string
	merged                   bool
	adjust                   func(string, map[string]any)
	listFlag                 string
}

func trackedServer(t *testing.T, repair bool) *trackedRemote {
	t.Helper()
	s := &trackedRemote{publicationServer: newPublicationServer(), authorID: 23, repoID: 41, pullID: 71}
	if repair {
		s.correction(t)
		s.body = "Maintainer intro\n" + strings.ReplaceAll(s.body, "\n", "\r\n") + "\nNotes"
	}
	return s
}

func (s *trackedRemote) client(t *testing.T) *Client {
	t.Helper()
	original := s.publicationServer.client(t).transport.(localTransport)
	return fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/repos/a/b/")
		s.ops = append(s.ops, key)
		emit := func(val any) {
			if err := json.NewEncoder(w).Encode(val); err != nil {
				t.Fatal(err)
			}
		}
		adjust := func(data map[string]any) map[string]any {
			if s.adjust != nil {
				s.adjust(key, data)
			}
			return data
		}
		pull := func() map[string]any {
			head := s.branch
			if s.prSHA != "" {
				head = s.prSHA
			}
			repo := func() map[string]any { return map[string]any{"id": s.repoID, "full_name": "a/b"} }
			row := map[string]any{
				"id": s.pullID, "number": s.number, "html_url": fmt.Sprintf("https://github.com/a/b/pull/%d", s.number),
				"draft": true, "state": s.state, "body": s.body,
				"user":      map[string]any{"id": int64(23), "type": "User", "login": "alice"},
				"base":      map[string]any{"ref": s.ref, "repo": repo(), "sha": s.base},
				"head":      map[string]any{"ref": s.p.Branch, "repo": repo(), "sha": head},
				"closed_at": nil, "merged_at": nil,
			}
			// Exercise sparse list, POST and PATCH replies. Only detail has
			// an explicit merged flag and can settle a terminal publication.
			if key == "GET pulls/7" {
				row["merged"] = s.merged
			}
			if s.state == "closed" {
				row["closed_at"] = "2026-10-05T12:00:00Z"
				if s.merged {
					row["merged_at"] = row["closed_at"]
					row["merge_commit_sha"] = strings.Repeat("e", 40)
				}
			}
			return adjust(row)
		}
		switch key {
		case "GET /user":
			emit(adjust(map[string]any{"id": s.authorID, "login": "alice", "type": "User"}))
		case "GET /repos/a/b":
			emit(adjust(map[string]any{"id": s.repoID, "full_name": "a/b"}))
		case "GET pulls":
			query := r.URL.Query()
			if query.Get("head") != "a:"+s.p.Branch || query.Get("per_page") != "2" || query.Get("state") != "all" || len(query) != 3 {
				t.Fatal("unsafe pull list", query)
			}
			switch s.listFlag {
			case "link":
				w.Header().Set("Link", `<https://api.github.com/repos/a/b/pulls?page=2>; rel="next"`)
			case "range":
				w.Header().Set("Content-Range", "items 0-0/2")
			case "partial":
				w.WriteHeader(206)
			case "null":
				emit(nil)
				return
			case "duplicate":
				emit([]any{pull(), pull()})
				return
			}
			if s.number == 0 {
				emit([]any{})
				return
			}
			emit([]any{pull()})
		case "GET pulls/7":
			emit(pull())
		case "GET git/ref/heads/main", "GET git/ref/heads/" + s.p.Branch:
			sha := s.branch
			if key == "GET git/ref/heads/main" {
				sha = s.base
			}
			if sha == "" {
				w.WriteHeader(404)
				return
			}
			emit(adjust(map[string]any{"ref": "refs/heads/" + strings.TrimPrefix(key, "GET git/ref/heads/"), "object": map[string]any{"sha": sha, "type": "commit"}}))
		case "POST git/refs", "PATCH git/refs/heads/" + s.p.Branch:
			if s.proof.Stage != "ref" || s.proof.HeadSHA == "" || s.proof.Marker != "" {
				t.Fatal("ref write without durable exact head")
			}
			original(w, r)
		case "POST pulls", "PATCH pulls/7":
			if key == "POST pulls" && s.proof.Stage != "create" || key == "PATCH pulls/7" && s.proof.Stage != "patch" || !proofHex.MatchString(s.proof.Marker) || s.proof.HeadSHA != s.branch {
				t.Fatal("write without proper checkpoint")
			}
			reply := httptest.NewRecorder()
			original(reply, r)
			if reply.Code != 200 {
				w.WriteHeader(reply.Code)
				return
			}
			emit(pull())
		default:
			if sha, ok := strings.CutPrefix(key, "GET git/commits/"); ok {
				c, found := s.commits[sha]
				if !found {
					w.WriteHeader(404)
					return
				}
				var parents []map[string]string
				for _, v := range c.Parents {
					parents = append(parents, map[string]string{"sha": v.SHA})
				}
				emit(adjust(map[string]any{"sha": sha, "tree": map[string]string{"sha": c.Tree.SHA}, "message": c.Message, "parents": parents}))
				return
			}
			original(w, r)
		}
	})
}

func (s *trackedRemote) save(next PublicationProof) error {
	if !s.proof.CanAdvance(next) || next.Validate(s.p) != nil {
		return errors.New("bad proof")
	}
	s.proof = next
	return nil
}

func (s *trackedRemote) replay(t *testing.T) (Pull, error) {
	t.Helper()
	// Simulate a new process loaded from a checkpoint, not the original
	// payload or the Client which issued the mutations.
	type journal struct {
		P Publication
		Q PublicationProof
	}
	raw, err := json.Marshal(journal{s.p, s.proof})
	if err != nil {
		t.Fatal(err)
	}
	var saved journal
	if err = json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	mark := len(s.ops)
	save := s.save
	readonly := saved.Q.Stage == "create" || saved.Q.Stage == "patch"
	if readonly {
		save = nil
	}
	result, err := s.client(t).PublishTracked(t.Context(), saved.P, saved.Q, save)
	if readonly {
		for _, op := range s.ops[mark:] {
			if !strings.HasPrefix(op, "GET ") || op == "GET /user" {
				t.Fatalf("replay performed %s", op)
			}
		}
	}
	return result, err
}

func TestTrackedPublicationRecovery(t *testing.T) {
	for _, lost := range []string{"POST git/trees", "POST git/commits", "POST git/refs", "POST pulls", "PATCH git/refs/heads/forgepilot/test", "PATCH pulls/7"} {
		t.Run(lost, func(t *testing.T) {
			repair := strings.HasPrefix(lost, "PATCH")
			s := trackedServer(t, repair)
			s.lose = lost
			if pr, err := s.replay(t); err == nil || pr != (Pull{}) {
				t.Fatal("missing simulated interruption")
			}
			if s.number > 0 {
				s.base = strings.Repeat("9", 40)
			}
			for range 2 {
				pr, err := s.replay(t)
				if err != nil || pr.Number != 7 || pr.URL != "https://github.com/a/b/pull/7" || pr.HeadSHA != s.branch || pr.Terminal != "" {
					t.Fatalf("restart: %+v %v", pr, err)
				}
			}
			if s.createRef != 1 || s.createPR != 1 || s.proof.HeadSHA != s.branch || !hasReceipt(s.p, s.proof, s.body) {
				t.Fatal("incorrect publication totals or receipt")
			}
			for b := range s.commitBodies {
				if strings.Contains(b, s.proof.Marker) {
					t.Fatal("receipt marker leaked to Git commit")
				}
			}
			if repair {
				if s.proof.Stage != "patch" || s.proof.PRID != s.pullID || s.patchRef != 1 || s.patchPR != 1 || len(s.commitBodies) != 2 {
					t.Fatal("duplicate or unbound correction")
				}
				if !strings.HasPrefix(s.body, "Maintainer intro") || !strings.HasSuffix(s.body, "Notes") || strings.Contains(s.body, "First") || strings.Count(s.body, "Second") != 1 {
					t.Fatal("lost maintainer notes")
				}
			} else if s.proof.Stage != "create" || s.proof.PRID != 0 || s.patchPR != 0 || s.patchRef != 0 || len(s.commitBodies) != 1 {
				t.Fatal("duplicate first publication")
			}
		})
	}
}

func TestTrackedTerminalAfterInterruption(t *testing.T) {
	for _, lost := range []string{"POST pulls", "PATCH pulls/7", "PATCH git/refs/heads/forgepilot/test"} {
		for _, terminal := range []string{"closed", "merged"} {
			for _, deleted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/deleted=%v", lost, terminal, deleted), func(t *testing.T) {
					s := trackedServer(t, strings.HasPrefix(lost, "PATCH"))
					s.lose = lost
					if _, err := s.replay(t); err == nil {
						t.Fatal("expected interruption")
					}
					s.prSHA, s.state, s.merged = s.branch, "closed", terminal == "merged"
					s.base = strings.Repeat("f", 40)
					if deleted {
						s.branch = ""
					}
					mark := len(s.ops)
					for range 2 {
						got, err := s.replay(t)
						if err != nil || got.Terminal != terminal || got.Number != 7 || got.HeadSHA != s.proof.HeadSHA {
							t.Fatalf("terminal %+v %v", got, err)
						}
					}
					for _, op := range s.ops[mark:] {
						if !strings.HasPrefix(op, "GET ") {
							t.Fatalf("terminal write %s", op)
						}
					}
					if s.createPR != 1 || s.patchPR > 1 || strings.Contains(lost, "git/refs") && s.patchPR != 0 {
						t.Fatal("replayed PR mutation")
					}
				})
			}
		}
	}
}

func TestTrackedCheckpointFailures(t *testing.T) {
	for _, stage := range []string{"ref", "create", "patch"} {
		for _, mode := range []string{"disk", "cancel", "race"} {
			t.Run(stage+"/"+mode, func(t *testing.T) {
				s := trackedServer(t, stage == "patch")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				fail := errors.New("cannot persist")
				_, err := s.client(t).PublishTracked(ctx, s.p, s.proof, func(next PublicationProof) error {
					if next.Stage == stage && mode == "disk" {
						return fail
					}
					if err := s.save(next); err != nil {
						return err
					}
					if next.Stage == stage {
						if mode == "cancel" {
							cancel()
						} else if stage == "patch" {
							s.body += "\nNew maintainer note"
						} else {
							s.branch = strings.Repeat("9", 40)
						}
					}
					return nil
				})
				want := map[string]error{"disk": fail, "cancel": context.Canceled, "race": ErrPublicationConflict}[mode]
				if !errors.Is(err, want) || stage == "ref" && s.createRef != 0 || stage == "create" && s.createPR != 0 || stage == "patch" && s.patchPR != 0 {
					t.Fatalf("got %v, expected %v; PR writes %d/%d", err, want, s.createPR, s.patchPR)
				}
				// A crash before delivery is indistinguishable from a lost
				// response. Never send a second POST or PATCH to find out.
				if stage != "ref" && mode != "disk" {
					if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) {
						t.Fatal("accepted missing receipt", got, err)
					}
				}
			})
		}
	}
}

func TestTrackedAppIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	private := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	for _, mode := range []string{"ok", "client-id", "wrong-app", "unsafe-slug", "wrong-type", "wrong-login", "no-id", "alias-key", "duplicate-key", "mixed-error"} {
		t.Run(mode, func(t *testing.T) {
			appID := "5"
			if mode == "client-id" {
				appID = "Iv1.client"
			}
			c := &Client{AppID: appID, InstallationID: "7", PrivateKey: private, cached: "installation", expires: time.Now().Add(time.Hour)}
			var calls int
			c.transport = localTransport(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" {
					t.Fatal("unexpected mutation")
				}
				switch r.URL.Path {
				case "/app":
					if token := r.Header.Get("Authorization"); !strings.HasPrefix(token, "Bearer ") || strings.Count(token, ".") != 2 {
						t.Fatal("missing App JWT")
					}
					app := `{"id":5,"client_id":"Iv1.client","slug":"forge-pilot"}`
					switch mode {
					case "wrong-app":
						app = `{"id":6,"slug":"forge-pilot"}`
					case "unsafe-slug":
						app = `{"id":5,"slug":"other/name"}`
					case "alias-key":
						app = `{"ID":5,"slug":"forge-pilot"}`
					case "duplicate-key":
						app = `{"id":6,"id":5,"slug":"forge-pilot"}`
					case "mixed-error":
						app = `{"id":5,"slug":"forge-pilot","errors":["private-marker"]}`
					}
					fmt.Fprint(w, app)
				case "/users/forge-pilot[bot]":
					if r.Header.Get("Authorization") != "Bearer installation" {
						t.Fatal("installation credential required")
					}
					actor := map[string]any{"login": "forge-pilot[bot]", "type": "Bot", "id": 125}
					switch mode {
					case "wrong-login":
						actor["login"] = "a[bot]"
					case "wrong-type":
						actor["type"] = "User"
					case "no-id":
						delete(actor, "id")
					}
					json.NewEncoder(w).Encode(actor)
				default:
					t.Fatal("unexpected App resolution endpoint", r.URL.Path)
				}
			})
			actual, err := c.trackedAuthor(t.Context())
			if mode == "ok" || mode == "client-id" {
				if err != nil || calls != 2 || actual.Type != "Bot" || actual.ID != 125 {
					t.Fatal("identity", actual, calls, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "private-marker") {
				t.Fatal("accepted or leaked invalid app identity", actual, err)
			}
		})
	}
}

func TestTrackedNeverAdoptsLegacyOutput(t *testing.T) {
	for _, lost := range []string{"POST git/refs", "POST pulls", "PATCH git/refs/heads/forgepilot/test", "PATCH pulls/7"} {
		t.Run(lost, func(t *testing.T) {
			s := trackedServer(t, strings.HasPrefix(lost, "PATCH"))
			s.lose = lost
			if _, err := s.publicationServer.client(t).Publish(t.Context(), s.p); err == nil {
				t.Fatal("missing interruption")
			}
			// The untracked commit message, parents, branch, author name,
			// tree and managed section can all match. None proves ownership.
			if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) {
				t.Fatal("claimed legacy publication", got, err)
			}
			for _, op := range s.ops {
				if !strings.HasPrefix(op, "GET ") {
					t.Fatal("legacy replay wrote", op)
				}
			}
		})
	}
}

func TestTrackedRejectsInconsistentEvidence(t *testing.T) {
	// Every case starts with the actual request reaching our GitHub double
	// and the response going missing. A single bad observation must prevent
	// all success outcomes, particularly a false merged result.
	for _, mode := range []string{
		"missing", "duplicate", "link", "range", "partial", "null", "changed-repo", "removed-receipt", "wrong-receipt", "duplicate-receipt", "body-mutated",
		"foreign-tip", "commit-message", "commit-tree", "commit-parent", "commit-id", "wrong-head", "short-head", "wrong-base", "wrong-branch", "fork",
		"repository-id", "wrong-author", "wrong-author-type", "missing-user", "wrong-url", "detail-id", "detail-body", "detail-state", "detail-head",
		"detail-merged-missing", "merged-without-time", "merged-without-sha", "open-merged", "missing-closed-at", "noncanonical-key", "mixed-error",
	} {
		t.Run(mode, func(t *testing.T) {
			s := trackedServer(t, false)
			s.lose = "POST pulls"
			if _, err := s.replay(t); err == nil {
				t.Fatal("expected interruption")
			}
			s.prSHA, s.state, s.merged = s.branch, "closed", true
			wrong := strings.Repeat("f", 40)
			switch mode {
			case "missing":
				s.number = 0
			case "duplicate", "link", "range", "partial", "null":
				s.listFlag = mode
			case "changed-repo":
				s.repoID++
			case "removed-receipt":
				s.body = strings.Replace(s.body, receiptComment(s.proof), "", 1)
			case "wrong-receipt":
				s.body = strings.Replace(s.body, s.proof.Marker, strings.Repeat("a", 64), 1)
			case "duplicate-receipt":
				s.body += "\n" + receiptComment(s.proof)
			case "body-mutated":
				s.body = strings.Replace(s.body, "First", "Replacement", 1)
			case "foreign-tip":
				s.branch = wrong
			}
			s.adjust = func(key string, row map[string]any) {
				if key == "GET git/commits/"+s.proof.HeadSHA {
					switch mode {
					case "commit-message":
						row["message"] = "unrelated"
					case "commit-tree":
						row["tree"] = map[string]string{"sha": wrong}
					case "commit-parent":
						row["parents"] = []map[string]string{{"sha": wrong}}
					case "commit-id":
						row["sha"] = wrong
					}
				}
				if key != "GET pulls" && key != "GET pulls/7" {
					return
				}
				user, base, head := row["user"].(map[string]any), row["base"].(map[string]any), row["head"].(map[string]any)
				switch mode {
				case "wrong-head":
					head["sha"] = wrong
				case "short-head":
					head["sha"] = s.proof.HeadSHA[:10]
				case "wrong-base":
					base["ref"] = "other"
				case "wrong-branch":
					head["ref"] = "forgepilot/other"
				case "repository-id":
					base["repo"].(map[string]any)["id"] = 72
				case "fork":
					head["repo"].(map[string]any)["full_name"] = "other/b"
				case "wrong-author":
					user["id"] = 88
				case "wrong-author-type":
					user["type"] = "Bot"
				case "missing-user":
					delete(row, "user")
				case "wrong-url":
					row["html_url"] = "https://example.invalid/a/b/pull/7"
				case "merged-without-time":
					row["merged_at"] = nil
				case "merged-without-sha":
					row["merge_commit_sha"] = nil
				case "open-merged":
					row["state"] = "open"
				case "missing-closed-at":
					row["closed_at"] = nil
				case "noncanonical-key":
					user["ID"] = 23
				case "mixed-error":
					row["errors"] = []string{"sensitive-response-body"}
				}
				if key == "GET pulls/7" {
					switch mode {
					case "detail-id":
						row["id"] = 81
					case "detail-body":
						row["body"] = "Other notes\n" + s.body
					case "detail-state":
						row["state"] = "open"
					case "detail-head":
						head["sha"] = wrong
					case "detail-merged-missing":
						delete(row, "merged")
					}
				}
			}
			if got, err := s.replay(t); err == nil || got != (Pull{}) || strings.Contains(err.Error(), s.proof.Marker) || strings.Contains(err.Error(), "sensitive-response-body") {
				t.Fatal("unsafe or misleading result", got, err)
			}
		})
	}
}

func TestTrackedCorrectionPreconditions(t *testing.T) {
	for _, mode := range []string{"retarget", "closed", "wrong-number", "foreign-push", "auth", "old-body-edited", "foreign-commit", "same-tree", "new-base", "base-after-commit", "unsafe-title", "missing-number"} {
		t.Run(mode, func(t *testing.T) {
			s := trackedServer(t, true)
			want := ErrPublicationConflict
			switch mode {
			case "retarget":
				s.ref = "develop"
			case "closed":
				s.state = "closed"
			case "wrong-number":
				s.number = 8
			case "foreign-push":
				s.branch = strings.Repeat("f", 40)
			case "auth":
				s.authorID++
			case "old-body-edited":
				s.body = strings.Replace(s.body, "First", "Edited", 1)
			case "foreign-commit":
				tip := s.commits[s.branch]
				tip.Message = "by a maintainer"
				s.commits[s.branch] = tip
			case "same-tree":
				s.p.Changes["new.go"] = "first"
				want = ErrNoProgress
			case "new-base":
				s.base = strings.Repeat("f", 40)
				want = ErrBaseChanged
			case "base-after-commit":
				s.after = func(op string) {
					if op == "POST git/commits" {
						s.base = strings.Repeat("f", 40)
					}
				}
				want = ErrBaseChanged
			case "unsafe-title":
				s.p.Title = "ghp_" + strings.Repeat("z", 36)
			case "missing-number":
				s.p.ExpectedPR = 0
			}
			got, err := s.replay(t)
			if mode == "old-body-edited" {
				if err != nil || got.Number != 7 || !strings.Contains(s.body, "Edited") || strings.Count(s.body, "Second") != 1 {
					t.Fatalf("lost edited section %v", err)
				}
				return
			}
			if err == nil || mode != "unsafe-title" && !errors.Is(err, want) || s.patchPR != 0 || s.patchRef != 0 || s.proof != (PublicationProof{}) {
				t.Fatal("unsafe correction", got, err)
			}
		})
	}
}

func TestTrackedIdentityImmutableAfterCheckpoint(t *testing.T) {
	for _, mode := range []string{"changed-actor", "branch-changed", "base-changed", "unexpected-pr", "different-original-pr", "closed-before-ref", "new-id-after-post", "untrusted-pat", "not-draft"} {
		t.Run(mode, func(t *testing.T) {
			repair := mode == "different-original-pr" || mode == "closed-before-ref"
			s := trackedServer(t, repair)
			if mode == "new-id-after-post" || mode == "untrusted-pat" || mode == "not-draft" {
				s.adjust = func(key string, row map[string]any) {
					if mode == "new-id-after-post" && key == "POST pulls" {
						s.pullID++
					}
					if mode == "untrusted-pat" && key == "GET /user" {
						row["type"] = "Bot"
					}
					if mode == "not-draft" && key == "POST pulls" {
						row["draft"] = false
					}
				}
			} else {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				_, err := s.client(t).PublishTracked(ctx, s.p, s.proof, func(next PublicationProof) error { cancel(); return s.save(next) })
				if !errors.Is(err, context.Canceled) || s.proof.Stage != "ref" {
					t.Fatal("failed to reach ref checkpoint", err)
				}
				switch mode {
				case "changed-actor":
					s.authorID++
				case "branch-changed":
					s.branch = strings.Repeat("e", 40)
				case "base-changed":
					s.base = strings.Repeat("f", 40)
				case "unexpected-pr":
					s.number = 7
					s.branch = s.proof.HeadSHA
				case "different-original-pr":
					s.pullID++
				case "closed-before-ref":
					s.state = "closed"
					s.merged = true
				}
			}
			if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) {
				t.Fatal("adopted mismatched publication", got, err)
			}
			if mode != "new-id-after-post" && mode != "not-draft" && (s.createRef > 0 && !repair || s.patchPR != 0 || s.patchRef != 0) {
				t.Fatal("wrote to changed target")
			}
		})
	}
}

func TestPublicationProof(t *testing.T) {
	for _, repair := range []bool{false, true} {
		s := trackedServer(t, repair)
		if _, err := s.replay(t); err != nil {
			t.Fatal(err)
		}
		end, ref := s.proof, s.proof
		ref.Stage, ref.Marker = "ref", ""
		var zero PublicationProof
		if zero.Validate(s.p) == nil || ref.Validate(s.p) != nil || end.Validate(s.p) != nil || !zero.CanAdvance(ref) || !ref.CanAdvance(end) ||
			zero.CanAdvance(end) || end.CanAdvance(end) || end.CanAdvance(ref) || ref.CanAdvance(ref) || ref.CanAdvance(zero) {
			t.Fatal("invalid proof progression")
		}
		for _, corrupt := range []func(*PublicationProof){
			func(q *PublicationProof) { q.Stage = "done" },
			func(q *PublicationProof) { q.RepoID = -1 },
			func(q *PublicationProof) { q.Digest = strings.Repeat("f", 64) },
			func(q *PublicationProof) { q.AuthorID = 0 },
			func(q *PublicationProof) { q.AuthorType = "Org" },
			func(q *PublicationProof) { q.HeadSHA = q.TreeSHA },
			func(q *PublicationProof) { q.HeadSHA = s.p.BaseSHA },
			func(q *PublicationProof) { q.TreeSHA = "abc" },
			func(q *PublicationProof) { q.Marker = strings.Repeat("a", 63) },
			func(q *PublicationProof) { q.Marker = strings.Repeat("C", 64) },
			func(q *PublicationProof) {
				if repair {
					q.PRID = 0
				} else {
					q.PRID = 71
				}
			},
		} {
			bad := end
			corrupt(&bad)
			if bad.Validate(s.p) == nil || ref.CanAdvance(bad) {
				t.Fatal("accepted corrupt proof")
			}
		}
		other := end
		other.AuthorID++
		if ref.CanAdvance(other) {
			t.Fatal("changed identity while advancing")
		}
		altered := s.p
		altered.PreparedAt = altered.PreparedAt.Add(time.Second)
		if end.Validate(altered) == nil {
			t.Fatal("proof not bound to exact publication")
		}
		mark := len(s.ops)
		if _, err := s.client(t).PublishTracked(t.Context(), altered, end, s.save); !errors.Is(err, ErrPublicationConflict) || mark != len(s.ops) {
			t.Fatal("invalid proof caused network access")
		}
	}
}

func TestTrackedStaleAfterRefRequiresReconciliation(t *testing.T) {
	s := trackedServer(t, false)
	s.after = func(op string) {
		if op == "POST git/refs" {
			s.base = strings.Repeat("f", 40)
		}
	}
	for range 2 {
		if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) || s.proof.Stage != "ref" || s.createPR != 0 || s.createRef != 1 {
			t.Fatal("stale branch should preserve checkpoint without creating PR", got, err)
		}
	}
}

func TestTrackedFreshReceiptsPerCorrection(t *testing.T) {
	s := trackedServer(t, false)
	pr, err := s.replay(t)
	if err != nil {
		t.Fatal(err)
	}
	before := s.proof
	s.proof = PublicationProof{}
	s.p.ExpectedHead, s.p.ExpectedPR = pr.HeadSHA, pr.Number
	s.p.Body = "Second"
	s.p.Changes["new.go"] = "second"
	s.body = "Notes\n" + strings.ReplaceAll(s.body, "\n", "\r\n") + "\nFooter"
	s.lose = "PATCH pulls/7"
	if _, err = s.replay(t); err == nil {
		t.Fatal("missing simulated response loss")
	}
	s.body = "Extra note\n" + strings.ReplaceAll(s.body, "\n", "\r\n")
	if got, err := s.replay(t); err != nil || got.HeadSHA != s.proof.HeadSHA || got.HeadSHA == pr.HeadSHA || got.Number != pr.Number || s.patchPR != 1 {
		t.Fatal("correction was not recovered", got, err)
	}
	if before.Marker == s.proof.Marker || strings.Contains(s.body, before.Marker) || !hasReceipt(s.p, s.proof, s.body) || !strings.Contains(s.body, "Notes") || !strings.HasSuffix(s.body, "Footer") {
		t.Fatal("reused receipt or destroyed maintainer notes")
	}
}
