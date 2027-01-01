package pilot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// Pause a real GitHub client's first HTTP read during cancellation. The
// automatic scan must not use the preview or start its own read until the
// cancelled transport has returned. No socket is opened.
func TestAutomaticScanPreemptsPreview(t *testing.T) {
	for _, kind := range []string{"cron", "periodic", "webhook", "disable"} {
		t.Run(kind, func(t *testing.T) {
			e, _ := liveHarness(t)
			repo := e.cfg.Repos[0].Name
			at := scheduleMinute()
			var id string
			if kind == "periodic" {
				e.cfg.Scanners = []string{"issue"}
			} else if kind == "webhook" {
				e.EnableWebhooks()
				sendSignal(t, e, webhook(1, "issue"))
			} else {
				id = testSchedule(t, e, "issue", "* * * * *")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, stopping, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			scanBefore := e.db.Scan
			var reads atomic.Int32
			prior := http.DefaultTransport
			defer func() { http.DefaultTransport = prior }()
			http.DefaultTransport = settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Path != "/repos/demo/checkout/issues" {
					return nil, errors.New("unexpected request")
				}
				if reads.Add(1) == 1 {
					close(started)
					<-r.Context().Done()
					close(stopping)
					<-release
					return nil, r.Context().Err()
				}
				w := httptest.NewRecorder()
				fmt.Fprint(w, `[{"number":88,"title":"fresh","state":"open","labels":[{"name":"forgepilot"}]}]`)
				return w.Result(), nil
			})
			e.forge = &forge.Client{Token: "local-mock", BaseURL: "https://example.invalid"}
			preview := make(chan error, 1)
			go func() {
				_, err := e.PreviewScan(ctx, repo, "issue")
				preview <- err
			}()
			select {
			case <-started:
			case err := <-preview:
				t.Fatal("preview did not read issues", err)
			case <-ctx.Done():
				t.Fatal("initial read blocked")
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if kind == "periodic" {
					_, _ = e.automaticScan(ctx, "", "", nil)
				} else if kind == "webhook" {
					e.webhookStep(ctx)
				} else {
					tick(e, ctx, at)
				}
			}()
			select {
			case <-stopping:
			case <-done:
				t.Fatal("automatic work lost to a preview", e.db.Schedules, e.db.Webhooks)
			case <-ctx.Done():
				t.Fatal("preview not interrupted")
			}
			if reads.Load() != 1 || e.Reindex(ctx, repo) == nil {
				t.Fatal("concurrent read while preview was stopping")
			}
			if _, err := e.automaticScan(ctx, "issue", repo, nil); !errors.Is(err, ErrScanBusy) {
				t.Fatal("two automatic scans claimed the same handoff", err)
			}
			if kind == "disable" {
				if _, err := e.UpdateSchedule(ScheduleCommand{ID: id, Action: "disable"}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal("cancelled schedule did not stop waiting")
				}
			}
			unblock()
			if err := <-preview; !errors.Is(err, context.Canceled) {
				t.Fatal("unexpected preview result", err)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("automatic scan did not finish")
			}
			if kind == "disable" {
				if e.db.Schedules[0].LastStatus != "cancelled" || reads.Load() != 1 || e.db.Scan != scanBefore || len(e.db.Tasks) != 1 {
					t.Fatal("cancelled waiter wrote a scan result")
				}
				if _, err := e.PreviewScan(ctx, repo, "issue"); err != nil {
					t.Fatal("gate not released", err)
				}
				return
			}
			if kind == "webhook" {
				if d := e.db.Webhooks[0]; d.Attempts != 1 || d.Status != "ok" {
					t.Fatal("webhook lost a retry", d)
				}
			} else if kind == "cron" {
				tick(e, ctx, at)
				if s := e.db.Schedules[0]; s.LastStatus != "ok" || s.LastAdded != 1 || !s.LastMinute.Equal(at) {
					t.Fatal("cron did not complete", s)
				}
			}
			if len(e.db.Tasks) != 2 || e.db.Tasks[0].IssueNumber != 88 || reads.Load() != 2 {
				t.Fatal("missing fresh scan or duplicate reads", len(e.db.Tasks), reads.Load())
			}
		})
	}
}

func TestPreviewHandoffCancellationRace(t *testing.T) {
	// Both simultaneous completions are valid. Exactly one party must
	// release the mutex whether the waiting scan or the preview wins.
	e := offline(t)
	for range 100 {
		ctx, cancel := context.WithCancel(t.Context())
		read, interrupt := context.WithCancel(t.Context())
		e.scanning.Lock()
		e.previewRead = &previewRead{cancel: interrupt, done: make(chan struct{})}
		done := make(chan error, 1)
		go func() { done <- e.acquireAutomaticScan(ctx, false) }()
		<-read.Done()
		go cancel()
		e.finishPreview()
		if err := <-done; err == nil {
			e.scanning.Unlock()
		} else if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if !e.scanning.TryLock() {
			t.Fatal("cancelled scan left the gate locked")
		}
		e.scanning.Unlock()
	}
}

func TestScanReadErrorsStayPrivate(t *testing.T) {
	e, rec := liveHarness(t)
	e.cfg.Scanners = []string{"issue", "ci", "todo"}
	const marker = "private-adapter-path"
	e.forge = &limitedForge{recorder: rec, onSnapshot: errors.New(marker)}
	n, err := e.Scan(t.Context(), "")
	if n != 1 || err == nil || strings.Contains(err.Error(), marker) || strings.Contains(e.db.Scan, marker) {
		t.Fatal("manual scan lost partial success or exposed its adapter error")
	}
	testSchedule(t, e, "todo", "* * * * *")
	tick(e, t.Context(), scheduleMinute())
	raw, err := os.ReadFile(e.path)
	if err != nil || e.db.Schedules[0].LastStatus != "failed" || strings.Contains(string(raw), marker) {
		t.Fatal("scheduled scan retained an adapter error", err)
	}
}
