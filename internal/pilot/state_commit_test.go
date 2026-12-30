package pilot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateCommitDirectoryFailure(t *testing.T) {
	for _, action := range []string{"authorize", "settings"} {
		t.Run(action, func(t *testing.T) {
			e, repo, _ := failedReview(t)
			task := e.db.Tasks[0]
			var commit func() error
			if action == "settings" {
				enqueueReview(t, e)
				req := policyPatch(t, e, `{"workers":3}`)
				req.ReviewGuard = previewImpact(t, e, req, 1).ReviewGuard
				commit = func() error { _, err := e.ApplySettings(req); return err }
			} else {
				q := reviewQuote(t, e)
				commit = func() error {
					return e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{q.Revision, true})
				}
			}
			before := callSnapshot(t, e)
			version, status := e.revision(), task.Status
			sawReplacement := false
			e.syncStateDir = func(path string) error {
				// Fail only once the replacement is visible at the real path.
				current, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, current) {
					sawReplacement = true
					return errors.New("private disk detail")
				}
				return nil
			}
			if err := commit(); err == nil || strings.Contains(err.Error(), "private disk detail") ||
				!sawReplacement || e.fault == nil || !e.db.Paused || e.revision() != version || task.Status != status {
				t.Fatal("failed commit did not freeze the original queue", err, sawReplacement)
			}
			if !bytes.Equal(before, callSnapshot(t, e)) {
				t.Fatal("failed operation survived on disk despite the in-memory rollback")
			}
			if e.step(t.Context()) {
				t.Fatal("work continued after a failed commit")
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(e.defaults, repo, e.models, e.test)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if reopened.revision() != version || reopened.db.Tasks[0].Status != status ||
				reviewQuote(t, reopened).Queued != (action == "settings") {
				t.Fatal("restart restored an unconfirmed change")
			}
		})
	}
}

func TestStateCommitInterruptedStartup(t *testing.T) {
	e, repo, _ := failedReview(t)
	original := callSnapshot(t, e)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	path := e.path + ".precommit"
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(e.defaults, repo, e.models, e.test)
	if err == nil {
		reopened.Close()
		t.Fatal("restarted with an unresolved previous snapshot")
	}
	if !strings.Contains(err.Error(), ".precommit") || !bytes.Equal(original, callSnapshot(t, e)) {
		t.Fatal("missing recovery instructions or snapshot mutated", err)
	}
	if err := os.Remove(e.path); err != nil {
		t.Fatal(err)
	}
	reopened, err = Open(e.defaults, repo, e.models, e.test)
	if err == nil {
		reopened.Close()
		t.Fatal("initialized an empty queue over an interrupted save")
	}
	if !strings.Contains(err.Error(), ".precommit") {
		t.Fatal("recovery diagnostic missing or first attempt leaked its lock", err)
	}
	if _, err := os.Lstat(e.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a replacement queue")
	}
}

func TestStateCommitBoundaries(t *testing.T) {
	const old = "confirmed"
	const next = "candidate"
	for _, stage := range []string{"init", "first-fail", "ok", "cleanup", "before", "rename", "undo", "blocked", "collision"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			path, tmp := filepath.Join(dir, "live.json"), filepath.Join(dir, ".state-new")
			marker := path + ".precommit"
			write := func(file, body string) {
				t.Helper()
				if err := os.WriteFile(file, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(file, want string) {
				t.Helper()
				got, err := os.ReadFile(file)
				if want == "" && errors.Is(err, os.ErrNotExist) {
					return
				}
				if err != nil || want == "" || string(got) != want {
					t.Fatalf("%s contains %q, want %q: %v", file, got, want, err)
				}
			}
			first := stage == "init" || stage == "first-fail"
			if !first {
				write(path, old)
			}
			if stage == "collision" {
				write(marker, "other")
			}
			if stage != "rename" {
				write(tmp, next)
			}
			failure := errors.New("sync failed")
			calls := 0
			err := commitSnapshot(tmp, path, func(file string) error {
				calls++
				if file != path {
					t.Fatal("wrong directory sync path")
				}
				if first {
					if calls == 1 {
						check(path, next)
						if stage == "first-fail" {
							return failure
						}
					}
					return nil
				}
				switch calls {
				case 1:
					check(path, old)
					check(marker, old)
					if stage == "before" {
						return failure
					}
				case 2:
					if stage == "before" || stage == "rename" {
						check(path, old)
						check(marker, "")
						return nil
					}
					check(path, next)
					check(marker, old)
					if stage == "blocked" {
						// Force the undo rename to fail and preserve the recovery point.
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
						if err := os.Mkdir(path, 0700); err != nil {
							t.Fatal(err)
						}
						return failure
					}
					if stage == "undo" {
						return failure
					}
				case 3:
					check(marker, "")
					if stage == "ok" || stage == "cleanup" {
						check(path, next)
						if stage == "cleanup" {
							return failure
						}
						return nil
					}
					check(path, old)
					return errors.New("undo sync failed")
				}
				return nil
			})
			want, previous := old, ""
			switch stage {
			case "ok", "init", "cleanup":
				want = next
				if err != nil || !first && calls != 3 {
					t.Fatal(err, calls)
				}
			case "collision":
				previous = "other"
				if !errors.Is(err, os.ErrExist) || calls != 0 {
					t.Fatal(err, calls)
				}
			case "rename":
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			case "blocked":
				if !errors.Is(err, failure) || checkStateCommit(path) == nil {
					t.Fatal(err)
				}
				check(marker, old)
				return
			default:
				if !errors.Is(err, failure) {
					t.Fatal(err)
				}
				if stage == "first-fail" {
					want = ""
				}
				if stage == "undo" && (calls != 3 || !strings.Contains(err.Error(), "undo sync failed")) {
					t.Fatal(err)
				}
			}
			check(path, want)
			check(marker, previous)
		})
	}
}
