package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

type scriptedPublisher struct {
	*recorder
	publish func(forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error)
}

func (s *scriptedPublisher) Snapshot(ctx context.Context, repo, branch string) (forge.Snapshot, error) {
	snap, err := s.recorder.Snapshot(ctx, repo, branch)
	snap.SHA = strings.Repeat("a", 40)
	return snap, err
}

func (s *scriptedPublisher) PublishTracked(_ context.Context, p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
	return s.publish(p, q, save)
}

func publicationStages(p forge.Publication) (forge.PublicationProof, forge.PublicationProof) {
	ref := forge.PublicationProof{Stage: "ref", Digest: digest(p), HeadSHA: strings.Repeat("c", 40), TreeSHA: strings.Repeat("d", 40), RepoID: 17, AuthorID: 19, AuthorType: "Bot"}
	if p.ExpectedPR > 0 {
		ref.PRID = 123
	}
	sent := ref
	sent.Stage = "create"
	if p.ExpectedPR > 0 {
		sent.Stage = "patch"
	}
	sent.Marker = strings.Repeat("f", 64)
	return ref, sent
}

func publicationSnapshot(t *testing.T, e *Engine, id string, q forge.PublicationProof) []byte {
	t.Helper()
	raw, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckState("live", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	var db State
	if json.Unmarshal(raw, &db) != nil || db.Proofs[id] != q || db.Tasks[0].JournalDigest != q.Digest || digest(db.Pending[id]) != q.Digest {
		t.Fatal("checkpoint did not reach durable state")
	}
	return raw
}

func reopenPublication(t *testing.T, e *Engine, f Forge, m Models) *Engine {
	t.Helper()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, f, m, e.test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

func TestPublicationProofRecovery(t *testing.T) {
	for _, stage := range []string{"ref", "create", "patch"} {
		for _, outcome := range []string{"pr_open", "closed", "merged"} {
			t.Run(stage+"/"+outcome, func(t *testing.T) {
				e, f := liveHarness(t)
				task := e.db.Tasks[0]
				if stage == "patch" {
					e.db.Bindings[task.ID] = PullIdentity{17, 123}
					task.Number, task.Head, task.PR = 9, strings.Repeat("b", 40), "https://github.com/demo/checkout/pull/9"
					task.Feedback = "failed: CI"
					f.status = taskSignal(task, "failed", "CI")
					f.status.BaseSHA = strings.Repeat("a", 40)
				}
				id := task.ID
				var want forge.PublicationProof
				var tag string
				var count int
				s := &scriptedPublisher{recorder: f}
				e.forge = s
				s.publish = func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
					count++
					ref, sent := publicationStages(p)
					if count == 1 {
						if q != (forge.PublicationProof{}) {
							t.Fatal("fresh claim not empty")
						}
						publicationSnapshot(t, e, id, forge.PublicationProof{Stage: "ready", Digest: digest(p)})
						if err := save(ref); err != nil {
							t.Fatal(err)
						}
						publicationSnapshot(t, e, id, ref)
						first, err := e.TaskDetail(AdminEntry(), id, "")
						if err != nil || !bytes.Contains(first.Body, []byte(`"publication_stage":"ref"`)) {
							t.Fatal("missing ref stage", err)
						}
						tag = first.ETag
						want = ref
						if stage != "ref" {
							if err = save(sent); err != nil {
								t.Fatal(err)
							}
							want = sent
							second, err := e.TaskDetail(AdminEntry(), id, tag)
							if err != nil || second.ETag == tag || !bytes.Contains(second.Body, []byte(`"publication_stage":"`+stage+`"`)) {
								t.Fatal("checkpoint didn't change detail validator")
							}
						}
						publicationSnapshot(t, e, id, want)
						return forge.Pull{}, errors.New("response lost")
					}
					if count != 2 || q != want || q.Digest != digest(p) {
						t.Fatal("wrong replay")
					}
					if stage == "ref" {
						if err := save(sent); err != nil {
							t.Fatal(err)
						}
					}
					terminal := outcome
					if terminal == "pr_open" {
						terminal = ""
					}
					return forge.Pull{RepoID: 17, PRID: 123, Number: 9, URL: "https://github.com/demo/checkout/pull/9", HeadSHA: sent.HeadSHA, Terminal: terminal}, nil
				}
				if !e.step(t.Context()) || task.Status != "queued" || count != 1 {
					t.Fatalf("first call: %s %s", task.Status, task.Error)
				}
				cost, prs := task.Cost, e.db.PRs
				if cost <= 0 || stage != "patch" && prs != 1 || stage == "patch" && prs != 0 {
					t.Fatal("bad initial accounting")
				}
				publicationSnapshot(t, e, id, want)
				// The scripted adapter reconciles without sending an HTTP
				// write. The request guards are exercised by the TCP tests.
				unreadable := &checkedIssues{Forge: s, before: func(int, *forge.Issue) error {
					return forge.ErrIssueDenied
				}}
				x := reopenPublication(t, e, unreadable, f)
				for _, view := range []string{"full", "summary", "report", "detail"} {
					var r TaskView
					var err error
					if view == "detail" {
						r, err = x.TaskDetail(AdminEntry(), id, "")
					} else {
						r, err = x.StateView(AdminEntry(), view, "")
					}
					if err != nil || len(r.Body) == 0 {
						t.Fatal(err)
					}
					for _, forbidden := range []string{"publication_proofs", "publication_digest", "author_id", "tree_sha", strings.Repeat("f", 64), "\"pending\":"} {
						if strings.Contains(string(r.Body), forbidden) {
							t.Fatal("private proof in", view, forbidden)
						}
					}
				}
				if _, err := x.TaskDetail(AccessEntry{Scope: "selected", Repositories: []string{"demo/no"}}, id, ""); !errors.Is(err, ErrNoTask) {
					t.Fatal("foreign task proof disclosed")
				}
				r := x.cfg.Repos[0]
				x.cfg.Repos[0].Paths = []string{"private/"}
				hidden, err := x.TaskDetail(AdminEntry(), id, "")
				if err != nil || bytes.Contains(hidden.Body, []byte("publication_stage")) {
					t.Fatal("hidden publication stage")
				}
				x.cfg.Repos[0] = r
				current := x.find(id)
				current.Next = time.Time{}
				if !x.step(t.Context()) || current.Source != "issue" || unreadable.count.Load() != 0 ||
					current.Status != outcome || current.Head != want.HeadSHA || current.Number != 9 || count != 2 ||
					current.JournalDigest != "" || current.Cost != cost || len(f.requested) != 1 || x.db.PRs != prs || len(x.db.Pending)+len(x.db.Proofs) != 0 {
					t.Fatalf("recovery %s %s (%d)", current.Status, current.Error, count)
				}
				y := reopenPublication(t, x, s, f)
				attempts := y.db.History[id]
				if len(attempts) != 2 || !attempts[1].Replay || attempts[1].PR != 9 || attempts[1].Status != outcome || attempts[1].Calls != 0 || y.step(t.Context()) || count != 2 {
					t.Fatal("incorrect persisted history")
				}
			})
		}
	}
}

func TestPublicationProofFailClosed(t *testing.T) {
	for _, mode := range []string{"no-ref", "switch-owner", "switch-head", "wrong-digest", "wrong-stage", "duplicate", "disabled", "limits", "storage", "late-obsolete", "unproven-terminal"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			task := e.db.Tasks[0]
			s := &scriptedPublisher{recorder: f}
			e.forge = s
			called := false
			s.publish = func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
				called = true
				ref, next := publicationStages(p)
				if mode != "no-ref" {
					if err := save(ref); err != nil {
						t.Fatal(err)
					}
				}
				switch mode {
				case "switch-owner":
					next.AuthorID++
				case "switch-head":
					next.HeadSHA = strings.Repeat("e", 40)
				case "wrong-digest":
					next.Digest = strings.Repeat("0", 64)
				case "wrong-stage":
					next.Stage = "patch"
				case "duplicate":
					next = ref
				case "disabled":
					applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
				case "limits":
					applyPolicy(t, e, `{"max_lines":1}`)
				case "storage":
					e.path = filepath.Join(t.TempDir(), "missing", "state")
				case "late-obsolete":
					return forge.Pull{}, forge.ErrBaseChanged
				case "unproven-terminal":
					return forge.Pull{RepoID: 17, PRID: 123, Number: 9, URL: "https://github.com/demo/checkout/pull/9", HeadSHA: ref.HeadSHA, Terminal: "merged"}, nil
				}
				err := save(next)
				if err == nil {
					t.Fatalf("invalid transition accepted: %s", mode)
				}
				return forge.Pull{}, err
			}
			path := e.path
			if !e.step(t.Context()) || !called || len(e.db.Pending) != 1 || task.JournalDigest == "" || task.Number != 0 {
				t.Fatal("unsafe publication")
			}
			if mode == "storage" {
				if e.fault == nil || !e.db.Paused {
					t.Fatal("continued after storage failure")
				}
				e.path = path
			} else if task.Status != "failed" {
				t.Fatal(task.Status)
			}
			q := e.db.Proofs[task.ID]
			if mode == "no-ref" && q.Stage != "ready" || mode != "no-ref" && q.Stage != "ref" {
				t.Fatal("invalid checkpoint persisted")
			}
			publicationSnapshot(t, e, task.ID, q)
		})
	}
}
