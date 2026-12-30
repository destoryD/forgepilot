package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func checkScanUnchanged(t *testing.T, e *Engine) func() {
	t.Helper()
	before, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	state, pulse := digest(e.db), e.revisionPulse
	return func() {
		t.Helper()
		after, err := os.ReadFile(e.path)
		if err != nil || !bytes.Equal(after, before) || state != digest(e.db) || pulse != e.revisionPulse || e.fault != nil {
			t.Fatal("preview changed the volume, view or runtime state", err)
		}
	}
}

func TestPreviewScanDemoReadOnly(t *testing.T) {
	e := offline(t)
	repo := e.cfg.Repos[0].Name
	e.db.Today, e.db.Day, e.db.Scan = e.cfg.Daily, "2000-01-01", "earlier scan"
	check := checkScanUnchanged(t, e)
	v, err := e.PreviewScan(t.Context(), repo, "")
	if err != nil || v.Repo != repo || v.Mode != "demo" || v.Source != "" || v.ScanLimit != 0 ||
		v.Remaining != e.cfg.Daily || v.Eligible != 3 || len(v.Items) != 3 || v.Truncated || v.Limited+v.Duplicates != 0 {
		t.Fatal(v, err)
	}
	for _, item := range v.Items {
		if !fileScanner(item.Source) || item.Status != "eligible" || item.IssueNumber != 0 || item.Title == "" {
			t.Fatal(item)
		}
	}
	if empty, err := e.PreviewScan(t.Context(), repo, "issue"); err != nil || empty.Items == nil || len(empty.Items) != 0 {
		t.Fatal("empty list must serialize as []", empty, err)
	}
	check()
	if n, err := e.ScanRepository(t.Context(), "", repo); err != nil || n != v.Eligible {
		t.Fatal(n, err)
	}
	again, err := e.PreviewScan(t.Context(), repo, "")
	if err != nil || again.Duplicates != 3 || again.Eligible != 0 || again.Remaining != e.cfg.Daily-3 {
		t.Fatal(again, err)
	}
	task := e.db.Tasks[0]
	if err := e.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	for _, paid := range []bool{false, true} {
		if paid {
			task.Cost = .01
		}
		v, err := e.PreviewScan(t.Context(), repo, "")
		if err != nil || (v.Duplicates == 3) != paid || (v.Eligible == 1) == paid {
			t.Fatal("cancellation and payment deduplication diverged", v, err)
		}
	}
}

func TestPreviewScanQuotas(t *testing.T) {
	e, rec := liveHarness(t)
	e.forge = &limitedIssues{recorder: rec}
	repo := e.cfg.Repos[0].Name
	for _, tc := range []struct{ remaining, limit, eligible int }{
		{0, 0, 0}, {1, 2, 1}, {2, 1, 1}, {9, 0, 9}, {10, 2, 2},
	} {
		e.cfg.Workflow = &Workflow{ScanLimit: workflowScanLimit(tc.limit)}
		e.cfg.Daily = e.db.Today + tc.remaining
		check := checkScanUnchanged(t, e)
		v, err := e.PreviewScan(t.Context(), repo, "issue")
		if err != nil || v.Remaining != tc.remaining || v.ScanLimit != tc.limit || v.Eligible != tc.eligible ||
			v.Duplicates != 11 || v.Limited != 9-tc.eligible || len(v.Items) != 20 || v.Items[0].Status != "duplicate" {
			t.Fatal(tc, v, err)
		}
		check()
	}
	if n, err := e.ScanRepository(t.Context(), "issue", repo); err != nil || n != 2 || len(e.db.Tasks) != 3 {
		t.Fatal("real scan does not match the last preview", n, err)
	}
}

func TestPreviewScanIssueProtocol(t *testing.T) {
	e, rec := liveHarness(t)
	e.cfg.Workflow = &Workflow{ScanTimeout: 10}
	r := e.cfg.Repos[0]
	r.Name = "demo/other"
	e.cfg.Repos = append(e.cfg.Repos, r)
	e.SetProviderKeys(map[string]string{"secondary": "fixture-loaded-passphrase"})
	e.forge = &forge.Client{Token: "fixture", BaseURL: "https://example.invalid"}
	prior := http.DefaultTransport
	defer func() { http.DefaultTransport = prior }()
	reads := 0
	http.DefaultTransport = settingsTransport(func(req *http.Request) (*http.Response, error) {
		reads++
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > 10*time.Second || req.Method != http.MethodGet ||
			req.URL.Path != "/repos/demo/other/issues" || req.URL.Query().Get("labels") != e.cfg.Label {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
		}
		w := httptest.NewRecorder()
		if reads == 1 {
			fmt.Fprintf(w, `[
				{"number":9,"title":"visible","state":"open","body":"private-body","labels":[{"name":"forgepilot"}]},
				{"number":10,"title":"filtered","state":"open","labels":[{"name":"other"}]},
				{"number":11,"title":"pull","state":"open","pull_request":{},"labels":[{"name":"forgepilot"}]},
				{"number":12,"title":%q,"state":"open","labels":[{"name":"forgepilot"}]}
			]`, strings.Repeat("v", 205)+"fixture-loaded-passphrase")
		} else {
			fmt.Fprint(w, `[{"number":77,"title":"fresh","state":"open","labels":[{"name":"forgepilot"}]}]`)
		}
		return w.Result(), nil
	})
	check := checkScanUnchanged(t, e)
	v, err := e.PreviewScan(t.Context(), r.Name, "issue")
	if err != nil || reads != 1 || v.Mode != "live" || v.Source != "issue" || v.Eligible != 2 || v.Duplicates != 0 ||
		len(v.Items) != 2 || v.Items[0].IssueNumber != 9 || v.Items[0].Title != "#9 visible" || v.Items[1].Title != privateText {
		t.Fatal(v, err)
	}
	raw, _ := json.Marshal(v)
	if bytes.Contains(raw, []byte("private-body")) || len(rec.requested)+len(rec.publications) != 0 {
		t.Fatal("preview exposed a body or invoked execution")
	}
	check()
	if n, err := e.ScanRepository(t.Context(), "issue", r.Name); err != nil || n != 1 || reads != 2 || e.db.Tasks[0].IssueNumber != 77 {
		t.Fatal("real scan reused a stale preview", n, err)
	}
}

type previewForge struct {
	*recorder
	files     map[string]string
	wait      func(context.Context)
	snapshots int
}

func (f *previewForge) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	if f.wait != nil {
		f.wait(ctx)
	}
	return f.recorder.Issues(ctx, repo, label)
}

func (f *previewForge) Snapshot(context.Context, string, string) (forge.Snapshot, error) {
	f.snapshots++
	return forge.Snapshot{SHA: "base", Files: f.files}, nil
}

func TestPreviewScanFilePolicyAndDisplayLimit(t *testing.T) {
	e, rec := liveHarness(t)
	e.cfg.Repos[0].ExcludePaths = []string{"src/internal/"}
	e.cfg.Scanners = []string{"ci", "todo", "missing_doc"}
	repo := e.cfg.Repos[0].Name
	e.SetProviderKeys(map[string]string{"secondary": "fixture-loaded-passphrase"})
	f := &previewForge{recorder: rec, files: map[string]string{
		"src/a.txt":              "// TODO(forgepilot): visible\n// TODO(forgepilot): token=masked\n// TODO(forgepilot): " + strings.Repeat("v", 210) + "fixture-loaded-passphrase\n// TODO(forgepilot): src/internal/hidden.go",
		"src/internal/hidden.go": "package hidden\n// TODO(forgepilot): forbidden",
		"outside/x":              "// TODO(forgepilot): forbidden",
		"src/generated":          "// DO NOT EDIT.\n// TODO(forgepilot): forbidden",
		"src/b.go":               "package a\nfunc Exported() {}",
	}}
	e.forge = f
	v, err := e.PreviewScan(t.Context(), repo, "")
	raw, _ := json.Marshal(v)
	if err != nil || v.Eligible != 6 || len(v.Items) != 6 || v.Items[0].Source != "ci" || v.Items[1].Title != "visible" ||
		bytes.Count(raw, []byte(privateText)) != 3 || f.snapshots != 1 {
		t.Fatal(v, err)
	}
	for _, forbidden := range []string{"src/", "forbidden", "masked", "fixture-", "lint failed", "description", "files"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatal("private discovery data in preview", forbidden)
		}
	}
	e.cfg.Daily = 1000
	f.files = map[string]string{}
	for i := range 150 {
		f.files[fmt.Sprintf("src/%03d.txt", i)] = "// TODO(forgepilot): a\n// TODO(forgepilot): b\n// TODO(forgepilot): c\n// TODO(forgepilot): d"
	}
	v, err = e.PreviewScan(t.Context(), repo, "todo")
	if err != nil || !v.Truncated || v.Eligible != 500 || len(v.Items) != 100 || v.Limited+v.Duplicates != 0 {
		t.Fatal("display cap changed discovery counts", v.Eligible, len(v.Items), err)
	}
}

func TestPreviewScanFailureIsAtomic(t *testing.T) {
	e, rec := liveHarness(t)
	e.cfg.Scanners = []string{"issue", "ci", "todo"}
	repo := e.cfg.Repos[0].Name
	f := &limitedForge{recorder: rec}
	e.forge = f
	fail := func(ctx context.Context, target, source string, want error) error {
		t.Helper()
		check := checkScanUnchanged(t, e)
		v, err := e.PreviewScan(ctx, target, source)
		if err == nil || want != nil && !errors.Is(err, want) || !reflect.DeepEqual(v, ScanPreview{}) || strings.Contains(err.Error(), "private") {
			t.Fatal("failed preview exposed partial data or raw error", v, err)
		}
		check()
		return err
	}
	ctx := t.Context()
	fail(ctx, "", "", nil)
	fail(ctx, "other/repo", "", nil)
	fail(ctx, repo, "fixme", nil)
	e.cfg.Disabled = []string{repo}
	fail(ctx, repo, "", nil)
	e.cfg.Disabled = nil
	e.db.RestoreReview.ID = "restore"
	fail(ctx, repo, "", ErrRestoreRequired)
	e.db.RestoreReview = RestoreReview{}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fail(canceled, repo, "", context.Canceled)
	expired, closeDeadline := context.WithDeadline(ctx, now().Add(-time.Second))
	defer closeDeadline()
	fail(expired, repo, "", context.DeadlineExceeded)
	until := now().Add(time.Minute)
	rate := fmt.Errorf("private response: %w", &forge.RateLimitError{RetryAt: until})
	f.active = rate
	if got := githubRetryAt(fail(ctx, repo, "", forge.ErrRateLimited)); got != until || f.reads != 0 {
		t.Fatal("preview bypassed a preflight gate or lost cooldown", got, f.reads)
	}
	f.active = nil
	f.onSnapshot = errors.New("private response")
	fail(ctx, repo, "", nil)
	f.onSnapshot = rate
	if got := githubRetryAt(fail(ctx, repo, "", forge.ErrRateLimited)); got != until || f.reads != 4 {
		t.Fatal("late rate limit was not preserved", got, f.reads)
	}
	n, err := e.ScanRepository(ctx, "", repo)
	if n != 1 || githubRetryAt(err) != until || e.db.Tasks[0].Source != "ci" || strings.Contains(e.db.Scan, "private") {
		t.Fatal("regular scan lost its partial-success behavior", n, err)
	}
}

func TestPreviewScanConcurrentChanges(t *testing.T) {
	for _, change := range []string{"disable", "restore", "cancel", "task"} {
		t.Run(change, func(t *testing.T) {
			e, rec := liveHarness(t)
			repo := e.cfg.Repos[0].Name
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started, resume := make(chan struct{}), make(chan struct{})
			f := &previewForge{recorder: rec, wait: func(ctx context.Context) {
				close(started)
				select {
				case <-ctx.Done():
				case <-resume:
				}
			}}
			e.forge = f
			var v ScanPreview
			var err error
			done := make(chan struct{})
			go func() {
				defer close(done)
				v, err = e.PreviewScan(ctx, repo, "")
			}()
			select {
			case <-started:
			case <-done:
				t.Fatal("preview did not enter the issue read", err)
			case <-time.After(5 * time.Second):
				t.Fatal("preview blocked before the issue read")
			}
			if _, err := e.ScanRepository(ctx, "issue", repo); err == nil {
				t.Fatal("scan overlapped preview")
			}
			if _, err := e.PreviewScan(ctx, repo, "issue"); err == nil {
				t.Fatal("second preview bypassed scan lock")
			}
			want := errScanChanged
			switch change {
			case "disable":
				applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
			case "restore":
				e.mu.Lock()
				e.db.RestoreReview.ID = "restore"
				e.mu.Unlock()
				want = ErrRestoreRequired
			case "cancel":
				cancel()
				want = context.Canceled
			case "task":
				if err := e.Create(repo, "concurrent", ""); err != nil {
					t.Fatal(err)
				}
			}
			close(resume)
			<-done
			if change == "task" {
				if err != nil || v.Remaining != e.cfg.Daily-2 || v.Duplicates != 1 {
					t.Fatal("ignored current queue at read completion", v, err)
				}
			} else if !errors.Is(err, want) || !reflect.DeepEqual(v, ScanPreview{}) || f.snapshots != 0 {
				t.Fatal("stale preview or later repository read", v, err, f.snapshots)
			}
		})
	}
}
