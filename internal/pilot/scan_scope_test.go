package pilot

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestScanScopeBeforeReads(t *testing.T) {
	e, rec := liveHarness(t)
	repo := e.cfg.Repos[0].Name
	f := &previewForge{recorder: rec, wait: func(context.Context) { t.Fatal("read before confirmation") }}
	e.forge = f
	applyPolicy(t, e, `{"scanners":["issue","todo"]}`)
	one := ScanScope{[]string{repo}, []string{"issue"}}
	both := ScanScope{[]string{repo}, []string{"todo", "issue"}}
	_, actor, err := e.MintForRepos("ops", "operator", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	reject := func(a AccessEntry, only, target string, wanted ScanScope, reason error) {
		t.Helper()
		check := checkScanUnchanged(t, e)
		n, err := e.ScanWithScope(t.Context(), a, only, target, wanted)
		if n != 0 || !errors.Is(err, reason) || f.snapshots != 0 {
			t.Fatal("unexpected guarded scan", n, err, f.snapshots)
		}
		check()
	}
	admin := AdminEntry()
	reject(admin, "", "", one, ErrScanScopeChanged)
	reject(admin, "issue", repo, both, ErrScanScopeChanged)
	reject(admin, "fixme", repo, one, ErrScanScopeChanged)
	reject(admin, "", "", ScanScope{[]string{repo}, []string{"todo", "todo"}}, ErrScanScopeChanged)
	reject(admin, "", "", ScanScope{[]string{repo}, []string{"todo", "ci"}}, ErrScanScopeChanged)
	reject(actor, "", "", both, ErrBulkForbidden)
	reject(actor, "", "other/repo", both, ErrBulkForbidden)
	if err := e.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	reject(actor, "", repo, both, ErrBulkForbidden)
	e.scanning.Lock()
	reject(admin, "", "", one, ErrScanBusy)
	e.scanning.Unlock()
	e.db.RestoreReview.ID = "restore"
	reject(admin, "", "", one, ErrRestoreRequired)
	e.db.RestoreReview = RestoreReview{}
	applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
	reject(admin, "", repo, both, ErrScanScopeChanged)
	reject(admin, "", "", both, ErrScanScopeChanged)
}

func TestScanScopeUsesConfirmedSettings(t *testing.T) {
	e, rec := liveHarness(t)
	cfg := e.defaults
	cfg.Data = t.TempDir()
	other := cfg.Repos[0]
	other.Name = "demo/other"
	cfg.Repos = append(slices.Clone(cfg.Repos), other)
	cfg.Scanners = []string{"issue"}
	cfg.Disabled = []string{other.Name}
	f := &previewForge{recorder: rec}
	x, err := Open(cfg, f, rec, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	original := ScanScope{[]string{"demo/checkout"}, []string{"issue"}}
	reads := 0
	f.wait = func(context.Context) {
		reads++
		if reads == 1 {
			// Admission must be complete and the engine lock released for
			// I/O. New settings apply only to the next scan.
			applyPolicy(t, x, `{"disabled_repos":[],"scanners":["issue","todo"]}`)
		}
	}
	if n, err := x.ScanWithScope(t.Context(), AdminEntry(), "", "", original); err != nil || n != 1 || reads != 1 || f.snapshots != 0 {
		t.Fatal("scan expanded mid-flight", n, err, reads, f.snapshots)
	}
	check := checkScanUnchanged(t, x)
	for _, tc := range []struct {
		source, repo string
		expected     ScanScope
	}{
		{"", "", original},
		{"issue", "", original},
		{"", "demo/checkout", original},
		{"issue", "", ScanScope{[]string{"demo/checkout", "demo/checkout"}, []string{"issue"}}},
	} {
		if n, err := x.ScanWithScope(t.Context(), AdminEntry(), tc.source, tc.repo, tc.expected); n != 0 || !errors.Is(err, ErrScanScopeChanged) || reads != 1 || f.snapshots != 0 {
			t.Fatal("stale settings reached a reader", n, err, reads, f.snapshots)
		}
	}
	check()
	if n, err := x.ScanWithScope(t.Context(), AdminEntry(), "issue", "demo/checkout", original); err != nil || n != 0 || reads != 2 || f.snapshots != 0 {
		t.Fatal("an unrelated setting invalidated an explicit selection", n, err)
	}
	all := ScanScope{[]string{other.Name, "demo/checkout"}, []string{"todo", "issue"}}
	if n, err := x.ScanWithScope(t.Context(), AdminEntry(), "", "", all); err != nil || n != 1 || reads != 4 || f.snapshots != 2 || x.db.Tasks[0].Repo != other.Name {
		t.Fatal("set comparison or scan order changed", n, err, reads, f.snapshots)
	}
	if all.Repositories[0] != other.Name || all.Sources[0] != "todo" || x.cfg.Scanners[0] != "issue" {
		t.Fatal("scan reordered caller or configuration slices")
	}
}
