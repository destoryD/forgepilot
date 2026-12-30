package forge

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every invocation gets a new client, as if resuming from the durable proof.
func guardedAttempt(t *testing.T, s *trackedRemote, ctx context.Context, guard func(context.Context, PublicationWrite) error) (Pull, error) {
	t.Helper()
	return s.client(t).PublishTracked(WithPublicationGuard(ctx, guard), s.p, s.proof, s.save)
}

func readOnlyAttempt(t *testing.T, s *trackedRemote) (Pull, error) {
	t.Helper()
	before, mark := s.proof, len(s.ops)
	got, err := guardedAttempt(t, s, t.Context(), func(_ context.Context, op PublicationWrite) error {
		t.Fatalf("guard on read-only recovery: %s", op)
		return nil
	})
	if before != s.proof || mark == len(s.ops) {
		t.Fatal("missing read or changed checkpoint")
	}
	for _, op := range s.ops[mark:] {
		if !strings.HasPrefix(op, "GET ") {
			t.Fatal("unexpected mutation", op)
		}
	}
	return got, err
}

func TestPublicationGuardStages(t *testing.T) {
	for _, stage := range []string{"create", "patch"} {
		t.Run(stage, func(t *testing.T) {
			s := trackedServer(t, stage == "patch")
			denied := errors.New("authorization withdrawn")
			start, commits, body := s.branch, s.createCommit, s.body
			block := func(stop PublicationWrite, want ...PublicationWrite) {
				t.Helper()
				var seen []PublicationWrite
				got, err := guardedAttempt(t, s, t.Context(), func(_ context.Context, op PublicationWrite) error {
					seen = append(seen, op)
					if op == stop {
						return denied
					}
					return nil
				})
				if err != denied || got != (Pull{}) || !slices.Equal(seen, want) || s.createCommit != commits+1 ||
					s.body != body || s.patchPR != 0 || stage == "create" && s.createPR != 0 {
					t.Fatalf("stop %s: %v, observed %v, ops %v", stop, err, seen, s.ops)
				}
			}
			block(BeforeRefWrite, BeforeRefWrite)
			ref := s.proof
			if ref.Stage != "ref" || s.branch != start || s.patchRef != 0 || stage == "create" && s.createRef != 0 {
				t.Fatal("ref changed despite refusal")
			}
			// The saved commit alone grants no permission to write a ref.
			block(BeforeRefWrite, BeforeRefWrite)
			block(BeforePullCheckpoint, BeforeRefWrite, BeforePullCheckpoint)
			if s.proof != ref || s.branch != ref.HeadSHA {
				t.Fatal("ref was not retained for reconciliation")
			}
			// With the branch already at the recorded head, skip the ref guard.
			block(BeforePullCheckpoint, BeforePullCheckpoint)
			block(BeforePullWrite, BeforePullCheckpoint, BeforePullWrite)
			if s.proof.Stage != stage || s.proof.Marker == "" || s.proof.HeadSHA != ref.HeadSHA ||
				s.ops[len(s.ops)-1] != "GET git/ref/heads/"+s.p.Branch {
				t.Fatal("final guard did not run after checkpoint and remote validation")
			}
			if got, err := readOnlyAttempt(t, s); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) {
				t.Fatal("accepted an unsent sealed pull request", got, err)
			}
		})
	}
}

func TestPublicationGuardInterruptedWrites(t *testing.T) {
	for _, mode := range []string{"create", "patch", "merged"} {
		t.Run(mode, func(t *testing.T) {
			s := trackedServer(t, mode != "create")
			s.lose = "POST git/refs"
			if mode != "create" {
				s.lose = "PATCH git/refs/heads/" + s.p.Branch
			}
			var seen []PublicationWrite
			allow := func(_ context.Context, op PublicationWrite) error {
				seen = append(seen, op)
				return nil
			}
			if _, err := guardedAttempt(t, s, t.Context(), allow); err == nil || s.proof.Stage != "ref" ||
				s.branch != s.proof.HeadSHA || !slices.Equal(seen, []PublicationWrite{BeforeRefWrite}) {
				t.Fatal("missing interrupted ref write", err, seen)
			}
			if mode == "merged" {
				s.state, s.merged, s.prSHA, s.branch = "closed", true, s.branch, ""
				if got, err := readOnlyAttempt(t, s); err != nil || got.Terminal != "merged" {
					t.Fatal("failed to recover terminal correction", got, err)
				}
				return
			}
			s.lose = "POST pulls"
			if mode == "patch" {
				s.lose = "PATCH pulls/7"
			}
			if _, err := guardedAttempt(t, s, t.Context(), allow); err == nil || s.proof.Stage != mode ||
				!slices.Equal(seen, []PublicationWrite{BeforeRefWrite, BeforePullCheckpoint, BeforePullWrite}) {
				t.Fatal("incorrect guards on resumed ref", err, seen)
			}
			if got, err := readOnlyAttempt(t, s); err != nil || got.Number != 7 || got.HeadSHA != s.branch {
				t.Fatal("lost reply was not reconciled", got, err)
			}
		})
	}
}

func TestPublicationGuardCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ctx = WithPublicationGuard(ctx, func(context.Context, PublicationWrite) error {
		t.Fatal("guard ran after cancellation")
		return nil
	})
	cancel()
	if WithPublicationGuard(ctx, nil) != ctx || checkPublicationGuard(ctx, BeforeRefWrite) != context.Canceled {
		t.Fatal("nil guard or cancellation not respected")
	}
	for _, stop := range []PublicationWrite{BeforeRefWrite, BeforePullCheckpoint, BeforePullWrite} {
		t.Run(string(stop), func(t *testing.T) {
			s := trackedServer(t, false)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			got, err := guardedAttempt(t, s, ctx, func(_ context.Context, op PublicationWrite) error {
				if op == stop {
					cancel()
				}
				return nil
			})
			if err != context.Canceled || got != (Pull{}) || s.createPR != 0 ||
				(stop == BeforePullWrite) != (s.proof.Stage == "create") || (stop == BeforeRefWrite) != (s.createRef == 0) {
				t.Fatalf("cancellation ignored: %v, %s, %v", err, s.proof.Stage, s.ops)
			}
		})
	}
}

func TestPublicationGuardIsolation(t *testing.T) {
	// Interleave two publications on one client, routing their requests to
	// separate in-memory remotes. Only the first dispatch must be refused.
	type remoteKey struct{}
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		r.Context().Value(remoteKey{}).(localTransport)(w, r)
	})
	waiting, done := make(chan struct{}), make(chan struct{})
	wait := func(t *testing.T, signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent publications blocked each other")
		}
	}
	var wg sync.WaitGroup
	for _, mode := range []string{"refused", "accepted"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.Run(mode, func(t *testing.T) {
				s := trackedServer(t, false)
				ctx := context.WithValue(t.Context(), remoteKey{}, s.client(t).transport)
				denied := errors.New("refused")
				if mode == "accepted" {
					defer close(done)
					wait(t, waiting)
				}
				ctx = WithPublicationGuard(ctx, func(_ context.Context, op PublicationWrite) error {
					if mode == "refused" && op == BeforeRefWrite {
						close(waiting)
						wait(t, done)
						return denied
					}
					return nil
				})
				got, err := c.PublishTracked(ctx, s.p, s.proof, s.save)
				if mode == "refused" {
					if err != denied || got != (Pull{}) || s.createRef != 0 || s.createPR != 0 {
						t.Fatal("refusal bypassed", got, err)
					}
				} else if err != nil || got.Number != 7 || s.createRef != 1 || s.createPR != 1 {
					t.Fatal("independent publication blocked", got, err)
				}
			})
		}()
	}
	wg.Wait()
}
