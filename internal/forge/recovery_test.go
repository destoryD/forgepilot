package forge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A stateful GitHub double. Lost responses occur AFTER the service has
// persisted a write, in contrast to errors that prevent the operation.
type publicationServer struct {
	p                                                    Publication
	base, branch, ref, state, body                       string
	number                                               int
	commits                                              map[string]gitCommit
	commitBodies                                         map[string]string
	createRef, patchRef, createPR, patchPR, createCommit int
	after                                                func(operation string)
	lose                                                 string
}

func newPublicationServer() *publicationServer {
	tree := strings.Repeat("b", 40)
	p := Publication{Repo: "a/b", Base: "main", BaseSHA: baseSHA, Branch: "forgepilot/test", Title: "Title", Body: "First", PreparedAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.FixedZone("local", 3600)), Changes: map[string]string{"new.go": "first"}}
	base := gitCommit{SHA: baseSHA}
	base.Tree.SHA = tree
	return &publicationServer{base: baseSHA, ref: p.Base, state: "open", p: p, commits: map[string]gitCommit{baseSHA: base}, commitBodies: map[string]string{}}
}

func (s *publicationServer) client(t *testing.T) *Client {
	t.Helper()
	return fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		pr := func() string {
			return fmt.Sprintf(`{"number":%d,"draft":true,"html_url":"https://github.com/a/b/pull/%d","state":%q,"body":%q,"base":{"ref":%q,"repo":{"full_name":"a/b"}},"head":{"ref":%q,"repo":{"full_name":"a/b"},"sha":%q}}`, s.number, s.number, s.state, s.body, s.ref, s.p.Branch, s.branch)
		}
		key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/repos/a/b/")
		respond := func(payload string) {
			if s.after != nil {
				s.after(key)
			}
			if s.lose == key {
				s.lose = ""
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, payload)
		}
		switch key {
		case "GET pulls":
			if s.number == 0 {
				respond("[]")
			} else {
				respond("[" + pr() + "]")
			}
		case "GET git/ref/heads/main":
			respond(fmt.Sprintf(`{"object":{"sha":%q}}`, s.base))
		case "GET git/ref/heads/" + s.p.Branch:
			if s.branch == "" {
				w.WriteHeader(404)
				return
			}
			respond(fmt.Sprintf(`{"object":{"sha":%q}}`, s.branch))
		case "GET git/trees/" + s.commits[baseSHA].Tree.SHA:
			respond(`{"tree":[]}`)
		case "POST git/trees":
			var req struct{ Tree []struct{ Content string } }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tree) != 1 {
				t.Fatal("bad tree request", err)
			}
			digit := "c"
			if req.Tree[0].Content == "second" {
				digit = "d"
			}
			respond(fmt.Sprintf(`{"sha":%q}`, strings.Repeat(digit, 40)))
		case "POST git/commits":
			s.createCommit++
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			var data struct {
				Message, Tree     string
				Parents           []string
				Author, Committer struct{ Name, Email, Date string }
			}
			if err := json.Unmarshal(raw, &data); err != nil {
				t.Fatal(err)
			}
			if data.Author != data.Committer || data.Author.Date != "2026-10-05T11:00:00Z" || data.Author.Name == "" || data.Author.Email == "" {
				t.Fatalf("non-deterministic identity: %v", data)
			}
			sha := s.commitBodies[string(raw)]
			if sha == "" {
				sha = fmt.Sprintf("%040x", len(s.commitBodies)+1)
				s.commitBodies[string(raw)] = sha
				commit := gitCommit{SHA: sha, Message: data.Message}
				commit.Tree.SHA = data.Tree
				for _, id := range data.Parents {
					commit.Parents = append(commit.Parents, struct{ SHA string }{id})
				}
				s.commits[sha] = commit
			}
			respond(fmt.Sprintf(`{"sha":%q}`, sha))
		case "POST git/refs", "PATCH git/refs/heads/" + s.p.Branch:
			var req struct {
				Ref, SHA string
				Force    bool
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Force || s.commits[req.SHA].SHA == "" {
				t.Fatal("unsafe ref update", err)
			}
			if r.Method == "POST" {
				if s.branch != "" || req.Ref != "refs/heads/"+s.p.Branch {
					t.Fatal("duplicate branch")
				}
				s.createRef++
			} else {
				if s.branch == "" || s.commits[req.SHA].Parents[0].SHA != s.branch {
					t.Fatal("non-fast-forward")
				}
				s.patchRef++
			}
			s.branch = req.SHA
			respond("{}")
		case "POST pulls", "PATCH pulls/7":
			var req struct {
				Body, Head, Base string
				Draft            bool
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if r.Method == "POST" {
				if s.number != 0 || !req.Draft || req.Head != s.p.Branch || req.Base != s.p.Base {
					t.Fatal("duplicate or misdirected PR")
				}
				s.number = 7
				s.createPR++
			} else {
				s.patchPR++
			}
			s.body = req.Body
			respond(pr())
		default:
			if sha, ok := strings.CutPrefix(key, "GET git/commits/"); ok && s.commits[sha].SHA != "" {
				if err := json.NewEncoder(w).Encode(s.commits[sha]); err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatalf("unexpected request %s", key)
		}
	})
}

func (s *publicationServer) correction(t *testing.T) {
	t.Helper()
	pr, err := s.client(t).Publish(t.Context(), s.p)
	if err != nil {
		t.Fatal(err)
	}
	s.p.ExpectedHead = pr.HeadSHA
	s.p.ExpectedPR = pr.Number
	s.p.Body = "Second"
	s.p.Changes["new.go"] = "second"
}

func TestPublicationRecovery(t *testing.T) {
	for _, lost := range []string{"POST git/commits", "POST git/refs", "POST pulls", "PATCH git/refs/heads/forgepilot/test", "PATCH pulls/7"} {
		t.Run(lost, func(t *testing.T) {
			s := newPublicationServer()
			correction := strings.HasPrefix(lost, "PATCH")
			if correction {
				s.correction(t)
				s.body = "Maintainer intro\n" + strings.ReplaceAll(s.body, "\n", "\r\n") + "\nNotes"
			}
			s.lose = lost
			if _, err := s.client(t).Publish(t.Context(), s.p); err == nil {
				t.Fatal("expected interrupted publication")
			}
			if s.number > 0 {
				s.base = strings.Repeat("9", 40)
			}
			// Simulate disk journal and a different Client on process restart.
			raw, err := json.Marshal(s.p)
			if err != nil {
				t.Fatal(err)
			}
			var replay Publication
			if err := json.Unmarshal(raw, &replay); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				pr, err := s.client(t).Publish(t.Context(), replay)
				if err != nil || pr.Number != 7 || pr.HeadSHA != s.branch {
					t.Fatalf("replay: %+v %v", pr, err)
				}
			}
			if s.createRef != 1 || s.createPR != 1 {
				t.Fatal("duplicate branch or PR", s.createRef, s.createPR)
			}
			if correction {
				if len(s.commitBodies) != 2 || s.patchRef != 1 || s.patchPR != 1 {
					t.Fatal("duplicate correction", len(s.commitBodies), s.patchRef, s.patchPR)
				}
				if strings.Contains(s.body, "First") || !strings.Contains(s.body, "Second") || !strings.HasPrefix(s.body, "Maintainer intro") || !strings.HasSuffix(s.body, "Notes") {
					t.Fatal(s.body)
				}
			} else if len(s.commitBodies) != 1 || s.patchRef != 0 || s.patchPR != 0 {
				t.Fatal("duplicate first publication", len(s.commitBodies), s.patchRef, s.patchPR)
			}
		})
	}
}

func TestPublicationConflicts(t *testing.T) {
	for _, test := range []string{"number", "retarget", "closed", "moved", "foreign-commit", "same-tree", "base-after-commit", "stale-unpublished", "metadata"} {
		t.Run(test, func(t *testing.T) {
			s := newPublicationServer()
			want := ErrPublicationConflict
			if test != "stale-unpublished" {
				s.correction(t)
			}
			switch test {
			case "number":
				s.number = 8
			case "retarget", "closed", "moved", "base-after-commit":
				s.after = func(op string) {
					if op == "POST git/commits" {
						switch test {
						case "retarget":
							s.ref = "develop"
						case "closed":
							s.state = "closed"
						case "moved":
							s.branch = strings.Repeat("f", 40)
						case "base-after-commit":
							s.base = strings.Repeat("a1", 20)
						}
					}
				}
				if test == "base-after-commit" {
					want = ErrBaseChanged
				}
			case "foreign-commit":
				tip := s.commits[s.branch]
				tip.Message = "by a maintainer"
				s.commits[s.branch] = tip
			case "same-tree":
				s.p.Changes["new.go"] = "first"
				want = ErrNoProgress
			case "stale-unpublished":
				s.after = func(op string) {
					if op == "POST git/refs" {
						s.base = strings.Repeat("e", 40)
					}
				}
			case "metadata":
				s.p.Title = "ghp_" + strings.Repeat("z", 36)
				if _, err := s.client(t).Publish(t.Context(), s.p); err == nil || s.createCommit != 1 {
					t.Fatal("credential published")
				}
				return
			}
			if _, err := s.client(t).Publish(t.Context(), s.p); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if s.patchPR != 0 || s.patchRef != 0 || test == "stale-unpublished" && s.createPR != 0 {
				t.Fatal("wrote to unverified branch or PR")
			}
		})
	}
}

func TestManagedBodyKeepsHumanEdits(t *testing.T) {
	s := newPublicationServer()
	s.correction(t)
	s.body = strings.Replace(s.body, "First", "An edited summary", 1)
	if _, err := s.client(t).Publish(t.Context(), s.p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.body, "An edited summary") || strings.Count(s.body, "Second") != 1 {
		t.Fatal(s.body)
	}
}
