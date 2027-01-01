package pilot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func TestScheduleDailyAdmission(t *testing.T) {
	for _, caps := range [][2]int{{6, 3}, {0, 0}} {
		t.Run(fmt.Sprint(caps), func(t *testing.T) {
			e, rec := liveHarness(t)
			applyPolicy(t, e, `{"daily_tasks":2}`)
			f := &limitedIssues{recorder: rec}
			e.forge = f
			at := scheduleMinute()
			addCappedSchedule(t, e, "* * * * *", caps[0])
			addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), caps[1])
			tick(e, t.Context(), at)
			s, peer := e.db.Schedules[0], e.db.Schedules[1]
			if f.scans != 1 || s.LastStatus != "ok" || s.LastAdded != 1 || s.LastError != "" ||
				peer.LastStatus != "coalesced" || peer.LastAdded != 0 || e.db.Today != 2 ||
				len(e.db.Tasks) != 2 || e.db.Tasks[0].IssueNumber != 10 || strings.Contains(e.db.Scan, quota.Error()) {
				t.Fatalf("last slot was not a normal stop: %+v %+v scan=%s", s, peer, e.db.Scan)
			}

			x, xr := bootCallSnapshot(t, e, callSnapshot(t, e))
			g := &limitedIssues{recorder: xr}
			x.forge = g
			tick(x, t.Context(), at)
			next := at.Add(time.Hour)
			tick(x, t.Context(), next)
			s, peer = x.db.Schedules[0], x.db.Schedules[1]
			if g.scans != 0 || s.LastStatus != "ok" || s.LastError != "" || s.LastAdded != 0 ||
				!s.LastMinute.Equal(next) || peer.LastStatus != "coalesced" || !peer.LastMinute.Equal(next) {
				t.Fatal("exhausted minute read the repository or lost its claim", g.scans, s, peer)
			}
			// A higher limit after restart must not replay the skipped minute.
			y, yr := bootCallSnapshot(t, x, callSnapshot(t, x))
			h := &limitedIssues{recorder: yr}
			y.forge = h
			applyPolicy(t, y, `{"daily_tasks":3}`)
			tick(y, t.Context(), next)
			if h.scans != 0 {
				t.Fatal("replayed the zero-slot claim")
			}
			tick(y, t.Context(), next.Add(time.Minute))
			if h.scans != 1 || y.db.Today != 3 || y.db.Schedules[0].LastAdded != 1 || y.db.Schedules[0].LastStatus != "ok" {
				t.Fatal("did not resume after limit increase", y.db.Schedules)
			}
		})
	}
}

func TestScheduleDailyFullPreservesPreview(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":1}`)
	testSchedule(t, e, "issue", "* * * * *")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var reads int
	e.forge = &previewForge{recorder: rec, wait: func(read context.Context) {
		reads++
		if reads == 1 {
			close(started)
			select {
			case <-read.Done():
			case <-release:
			}
		}
	}}
	result := make(chan error, 1)
	go func() {
		_, err := e.PreviewScan(ctx, "demo/checkout", "issue")
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatal("preview did not begin", err)
	}
	tick(e, ctx, scheduleMinute())
	close(release)
	if err := <-result; err != nil || reads != 1 || e.db.Schedules[0].LastStatus != "ok" || e.db.Schedules[0].LastAdded != 0 {
		t.Fatal("full schedule interrupted preview or read the repository", err, reads, e.db.Schedules)
	}
}

func TestScheduleDailyExhaustedDuringHandoff(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":2}`)
	f := &limitedIssues{recorder: rec}
	e.forge = f
	testSchedule(t, e, "issue", "* * * * *")
	// Simulate the final slot being taken after cancellation is requested
	// but before the preview releases the scan mutex.
	e.scanning.Lock()
	e.previewRead = &previewRead{done: make(chan struct{}), cancel: func() {
		defer e.finishPreview()
		if err := e.Create("demo/checkout", "another writer", ""); err != nil {
			t.Fatal(err)
		}
	}}
	tick(e, t.Context(), scheduleMinute())
	s := e.db.Schedules[0]
	if f.scans != 0 || e.db.Today != 2 || s.LastStatus != "ok" || s.LastAdded != 0 || !e.scanning.TryLock() {
		t.Fatal("missed quota change while waiting for preview", f.scans, s)
	}
	e.scanning.Unlock()
}

func TestScheduleDailyStorageFaultBeforeHandoff(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":1}`)
	f := &limitedIssues{recorder: rec}
	e.forge = f
	id := testSchedule(t, e, "issue", "* * * * *")
	plan, child, ok := e.claimSchedule(t.Context(), id, scheduleMinute())
	if !ok {
		t.Fatal("minute not claimed")
	}
	defer plan.cancel()
	e.fault = errors.New("storage detail")
	n, err := e.automaticScan(child, plan.Source, plan.Repo, &plan)
	if err == nil || err.Error() != "请先修复数据存储" || n != 0 || f.scans != 0 {
		t.Fatal("quota masked a storage failure", err, n, f.scans)
	}
}

func TestScheduleDailyCrashAfterLastSlot(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":2}`)
	at := scheduleMinute()
	id := addCappedSchedule(t, e, "* * * * *", 0)
	addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), 3)
	plan, child, ok := e.claimSchedule(t.Context(), id, at)
	if !ok {
		t.Fatal("minute not claimed")
	}
	defer plan.cancel()
	if err := e.enqueueContext(child, issueCandidate(plan.Repo, forge.Issue{Number: 23, Title: "new"}), &plan); err != nil {
		t.Fatal(err)
	}
	// Boot the saved task and both claims before executeSchedule can
	// persist the leader's final status.
	x, rec := bootCallSnapshot(t, e, callSnapshot(t, e))
	f := &limitedIssues{recorder: rec}
	x.forge = f
	tick(x, t.Context(), at)
	if f.scans != 0 || x.db.Today != 2 || len(x.db.Tasks) != 2 ||
		x.db.Schedules[0].LastStatus != "interrupted" || x.db.Schedules[0].LastAdded != 1 || !x.db.Schedules[0].LastAddedKnown ||
		x.db.Schedules[1].LastStatus != "coalesced" || x.db.Schedules[1].LastAdded != 0 {
		t.Fatal("lost an admission or replayed an interrupted minute", x.db.Schedules)
	}
	tick(x, t.Context(), at.Add(time.Minute))
	if f.scans != 0 || x.db.Schedules[0].LastStatus != "ok" || x.db.Schedules[0].LastAdded != 0 {
		t.Fatal("restart lost the daily limit", x.db.Schedules)
	}
}

func TestScheduleAdmissionRollback(t *testing.T) {
	e, rec := liveHarness(t)
	f := &limitedIssues{recorder: rec}
	e.forge = f
	at := scheduleMinute()
	addCappedSchedule(t, e, "* * * * *", 3)
	addCappedSchedule(t, e, fmt.Sprintf("%d * * * *", at.Minute()), 2)
	// Fail the second admission after the replacement snapshot becomes
	// visible. Duplicate issues from limitedIssues must never count.
	sawSecond := false
	e.syncStateDir = func(string) error {
		db := readCallState(t, callSnapshot(t, e))
		leader, peer := db.Schedules[0], db.Schedules[1]
		if leader.LastAdded != len(db.Tasks)-1 || db.Today != len(db.Tasks) || peer.LastAdded != 0 {
			t.Fatal("torn snapshot", len(db.Tasks), db.Today, leader, peer)
		}
		if len(db.Tasks) == 3 {
			sawSecond = true
			return errors.New("directory sync failed")
		}
		return nil
	}
	tick(e, t.Context(), at)
	if !sawSecond || f.scans != 1 || e.fault == nil || !e.db.Paused ||
		len(e.db.Tasks) != 2 || e.db.Today != 2 || e.db.Tasks[0].IssueNumber != 10 ||
		e.db.Schedules[0].LastAdded != 1 || e.db.Schedules[0].LastStatus != "failed" {
		t.Fatal("failed admission survived in memory", e.db.Schedules, e.db.Today)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	tick(x, t.Context(), at)
	s, peer := x.ScheduleBoard().Schedules[0], x.db.Schedules[1]
	if len(x.db.Tasks) != 2 || x.db.Today != 2 || x.db.Tasks[0].IssueNumber != 10 ||
		s.LastAdded != 1 || !s.LastAddedKnown || s.LastStatus != "interrupted" ||
		peer.LastAdded != 0 || peer.LastStatus != "coalesced" {
		t.Fatal("restart lost the committed count or revived a failed admission", s, peer)
	}
}

func TestScheduleInterruptedZeroAndLegacyCount(t *testing.T) {
	e, _ := liveHarness(t)
	at := scheduleMinute()
	id := addCappedSchedule(t, e, "* * * * *", 1)
	plan, _, ok := e.claimSchedule(t.Context(), id, at)
	if !ok {
		t.Fatal("minute not claimed")
	}
	defer plan.cancel()
	// Same repository and source, but not admitted by this worker.
	if err := e.enqueue(issueCandidate(plan.Repo, forge.Issue{Number: 23, Title: "unrelated"})); err != nil {
		t.Fatal(err)
	}
	current := callSnapshot(t, e)
	x, _ := bootCallSnapshot(t, e, current)
	if s := x.ScheduleBoard().Schedules[0]; s.LastStatus != "interrupted" || !s.LastAddedKnown || s.LastAdded != 0 {
		t.Fatal("lost a verified zero", s)
	}
	for _, status := range []string{"running", "interrupted"} {
		db := readCallState(t, current)
		db.Schedules[0].LastStatus = status
		db.Schedules[0].LastAddedKnown = false
		y, rec := bootCallSnapshot(t, e, encodeCallState(t, db))
		f := &limitedIssues{recorder: rec}
		y.forge = f
		tick(y, t.Context(), at)
		if s := y.ScheduleBoard().Schedules[0]; s.LastStatus != "interrupted" || s.LastAddedKnown || s.LastAdded != 0 || f.scans != 0 {
			t.Fatal("legacy count inferred or old minute replayed", status, s)
		}
		tick(y, t.Context(), at.Add(time.Minute))
		if s := y.ScheduleBoard().Schedules[0]; s.LastStatus != "ok" || s.LastAddedKnown || s.LastAdded != 1 || f.scans != 1 {
			t.Fatal("next occurrence did not save a final count", s)
		}
	}
}

func TestScheduleDailyAccountingDay(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":1}`)
	f := &limitedIssues{recorder: rec}
	e.forge = f
	testSchedule(t, e, "issue", "* * * * *")
	at := scheduleMinute()
	// A clock correction must not reopen an exhausted ledger.
	e.db.Day = now().AddDate(0, 0, 1).Format(time.DateOnly)
	tick(e, t.Context(), at)
	if f.scans != 0 || e.db.Today != 1 || e.db.Schedules[0].LastStatus != "ok" {
		t.Fatal("backward correction released a slot", f.scans, e.db.Schedules)
	}
	e.db.Day = now().AddDate(0, 0, -1).Format(time.DateOnly)
	tick(e, t.Context(), at.Add(time.Minute))
	if f.scans != 1 || e.db.Today != 1 || e.db.Day != now().Format(time.DateOnly) ||
		e.db.Schedules[0].LastAdded != 1 || e.db.Schedules[0].LastStatus != "ok" {
		t.Fatal("stale daily count prevented the next day's scan", e.db.Schedules)
	}
}

type scheduleDailyRace struct {
	*recorder
	consume func()
	err     error
}

func (f *scheduleDailyRace) Issues(context.Context, string, string) ([]forge.Issue, error) {
	f.consume()
	return []forge.Issue{{Number: 77, Title: "new issue"}}, f.err
}

func TestScheduleDailyConcurrentAdmission(t *testing.T) {
	for _, readErr := range []error{nil, errors.New("partial read")} {
		e, rec := liveHarness(t)
		applyPolicy(t, e, `{"daily_tasks":2}`)
		testSchedule(t, e, "issue", "* * * * *")
		e.forge = &scheduleDailyRace{recorder: rec, err: readErr, consume: func() {
			if err := e.Create("demo/checkout", "take final slot", ""); err != nil {
				t.Fatal(err)
			}
		}}
		tick(e, t.Context(), scheduleMinute())
		s := e.db.Schedules[0]
		if len(e.db.Tasks) != 2 || e.db.Today != 2 || e.db.Tasks[0].Source != "manual" ||
			s.LastAdded != 0 || strings.Contains(s.LastError, quota.Error()) || strings.Contains(e.db.Scan, quota.Error()) {
			t.Fatal("concurrent admission not respected", s, e.db.Scan)
		}
		if readErr == nil && (s.LastStatus != "ok" || s.LastError != "") ||
			readErr != nil && (s.LastStatus != "failed" || s.LastError != scanReadError(readErr).Error()) {
			t.Fatal("incorrect read result", readErr, s)
		}
	}
}

func TestScheduleDailyOnlyAffectsCron(t *testing.T) {
	e, rec := liveHarness(t)
	applyPolicy(t, e, `{"daily_tasks":1}`)
	f := &limitedIssues{recorder: rec}
	e.forge = f
	v, err := e.PreviewScan(t.Context(), "demo/checkout", "issue")
	if err != nil || v.Remaining != 0 || v.Limited != 9 || f.scans != 1 {
		t.Fatal("manual preview failed", err, v)
	}
	if n, err := e.Scan(t.Context(), "issue"); n != 0 || !errors.Is(err, quota) || f.scans != 2 {
		t.Fatal("manual scan lost the quota error", n, err)
	}
	e.EnableWebhooks()
	sendSignal(t, e, webhook(1, "issue"))
	e.webhookStep(t.Context())
	if d := e.db.Webhooks[0]; d.Status != "failed" || d.Attempts != 1 || f.scans != 3 {
		t.Fatal("webhook lost its quota handling", d, f.scans)
	}
}
