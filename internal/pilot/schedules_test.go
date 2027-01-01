package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func TestScheduleBoardDailySnapshot(t *testing.T) {
	e, _ := liveHarness(t)
	addCappedSchedule(t, e, "* * * * *", 7)
	day := now().UTC()
	later := day.AddDate(0, 0, 2).Format(time.DateOnly)
	e.db.Day, e.db.Today = later, e.cfg.Daily+1
	before := callSnapshot(t, e)
	b := e.ScheduleBoard()
	if b.QuotaDay != later || b.Remaining != 0 || b.Schedules[0].EffectiveLimit != 7 || !bytes.Equal(before, callSnapshot(t, e)) {
		t.Fatalf("clock rollback, lower cap or ledger write: %+v", b)
	}
	e.db.Day = day.AddDate(0, 0, -1).Format(time.DateOnly)
	before = callSnapshot(t, e)
	fresh := e.ScheduleBoard()
	if fresh.QuotaDay <= e.db.Day || fresh.Remaining != e.cfg.Daily ||
		fresh.Schedules[0].Revision != b.Schedules[0].Revision || !bytes.Equal(before, callSnapshot(t, e)) {
		t.Fatalf("daily forecast mutated ledger or edit revision: %+v", fresh)
	}
}

func TestScheduleCron(t *testing.T) {
	parseTime := func(s string) time.Time {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for _, tc := range []struct{ expr, after, next string }{
		{"* * * * *", "2026-01-01T23:59:59Z", "2026-01-02T00:00:00Z"},
		{"10,20,55 8-18/2 * * 1-5", "2026-01-02T18:55:00Z", "2026-01-05T08:10:00Z"},
		{"5/20 * * * *", "2026-01-02T18:09:00Z", "2026-01-02T18:25:00Z"},
		{"0 */2 1,15 1,7 *", "2026-01-15T22:01:20Z", "2026-07-01T00:00:00Z"},
		{"0 0 29 2 *", "2096-02-29T14:00:00Z", "2104-02-29T00:00:00Z"},
		{"15 9 * * 7", "2026-01-03T12:00:00Z", "2026-01-04T09:15:00Z"},
		{"0 6 15 * 1", "2026-01-14T12:00:00Z", "2026-01-15T06:00:00Z"},
		{"0 6 15 * 1", "2026-01-15T12:00:00Z", "2026-01-19T06:00:00Z"},
		{"*/15 9-10 * * *", "2026-01-02T17:40:30+08:00", "2026-01-02T09:45:00Z"},
	} {
		p, err := parseCron(tc.expr)
		if err != nil {
			t.Fatal(tc.expr, err)
		}
		got := p.next(parseTime(tc.after))
		if !got.Equal(parseTime(tc.next)) || !p.matches(got) {
			t.Fatalf("%s after %s: got %s, expected %s", tc.expr, tc.after, got, tc.next)
		}
	}
	for _, invalid := range []string{"", "@daily", "*/2 * * *", "* * * * * *", "* * * * *\n", "60 * * * *", "1,,2 * * * *", "* -1 * * *", "* 0 0 * *", "* 0 1 13 *", "* 0 1 1 8", "1-2-3 0 * * *", "4-1 0 * * *", "*/0 * * * *", "*/61 * * * *", "*/1/2 * * * *", "* * * * MON", "* * * * +2", "* * * * $HOME", strings.Repeat(" ", 128) + "* * * * *"} {
		if _, err := parseCron(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func scheduleRequest(source, cron string) ScheduleCommand {
	enabled := true
	return ScheduleCommand{Action: "create", Repo: "demo/checkout", Source: source, Cron: cron, Enabled: &enabled}
}
func testSchedule(t *testing.T, e *Engine, source, cron string) string {
	t.Helper()
	req := scheduleRequest(source, cron)
	req.ConfirmLive = true
	id, err := e.UpdateSchedule(req)
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	return id
}
func scheduleMinute() time.Time { return now().Add(2 * time.Minute).Truncate(time.Minute) }
func tick(e *Engine, ctx context.Context, at time.Time) {
	e.tickSchedules(ctx, func() time.Time { return at })
}

func TestScheduleLifecycle(t *testing.T) {
	e := offline(t)
	id := testSchedule(t, e, "todo", "* * * * *")
	if other := testSchedule(t, e, "todo", "*/1   * * * *"); other != id {
		t.Fatal("duplicate schedule")
	}
	if _, err := e.UpdateSchedule(scheduleRequest("issue", "* * * * *")); err == nil {
		t.Fatal("unsupported demo source")
	}
	if _, err := e.UpdateSchedule(scheduleRequest("todo", "0 0 31 2 *")); err == nil {
		t.Fatal("impossible cron date")
	}
	at := scheduleMinute()
	ctx := t.Context()
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	tick(e, ctx, at)
	if len(e.db.Tasks) != 0 || !e.ScheduleBoard().Schedules[0].Next.IsZero() {
		t.Fatal("paused scan dispatched")
	}
	if err := e.Pause(false); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Minute)
	tick(e, ctx, at)
	s := e.ScheduleBoard().Schedules[0]
	if len(e.db.Tasks) != 1 || s.LastStatus != "ok" || !s.LastMinute.Equal(at) || s.LastAdded != 1 || !s.Next.Equal(at.Add(time.Minute)) {
		t.Fatal(s)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	tick(x, ctx, at)
	if x.db.Schedules[0].LastAdded != 1 {
		t.Fatal("same minute was re-run after restart")
	}
	if _, err := x.UpdateSchedule(ScheduleCommand{ID: id, Action: "disable"}); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Minute)
	tick(x, ctx, at)
	if x.db.Schedules[0].LastMinute.Equal(at) {
		t.Fatal("disabled schedule ran")
	}
	if _, err := x.UpdateSchedule(ScheduleCommand{ID: id, Action: "enable"}); err != nil {
		t.Fatal(err)
	}
	x.cfg.Disabled = []string{"demo/checkout"}
	tick(x, ctx, at)
	if x.db.Schedules[0].LastStatus != "unavailable" || x.ScheduleBoard().Schedules[0].Available {
		t.Fatal(x.db.Schedules)
	}
	x.cfg.Disabled = nil
	x.cfg.Scanners = []string{"missing_test"}
	tick(x, ctx, at.Add(time.Minute))
	if x.db.Schedules[0].LastStatus != "unavailable" {
		t.Fatal("disabled source dispatched")
	}
	if _, err := x.UpdateSchedule(ScheduleCommand{ID: id, Action: "remove"}); err != nil || len(x.db.Schedules) != 0 {
		t.Fatal(err)
	}
}

func TestScheduleInterruptedClaimAndBusyScan(t *testing.T) {
	e := offline(t)
	id := testSchedule(t, e, "todo", "* * * * *")
	at := scheduleMinute()
	plan, _, ok := e.claimSchedule(t.Context(), id, at)
	if !ok {
		t.Fatal("could not claim")
	}
	plan.cancel()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(e.defaults, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	tick(x, t.Context(), at)
	if x.db.Schedules[0].LastStatus != "interrupted" || len(x.db.Tasks) != 0 {
		t.Fatal("interrupted run replayed")
	}
	at = at.Add(time.Minute)
	x.scanning.Lock()
	tick(x, t.Context(), at)
	x.scanning.Unlock()
	tick(x, t.Context(), at)
	if x.db.Schedules[0].LastStatus != "failed" || x.db.Schedules[0].LastAddedKnown ||
		len(x.db.Tasks) != 0 || !strings.Contains(x.db.Schedules[0].LastError, "正在进行") {
		t.Fatal("overlapping scan", x.db.Schedules)
	}
	tick(x, t.Context(), at.Add(time.Minute))
	if x.db.Schedules[0].LastStatus != "ok" || len(x.db.Tasks) != 1 {
		t.Fatal("did not recover next minute")
	}
}

type cronRepository struct {
	*recorder
	calls   atomic.Int32
	entered chan struct{}
}

func (r *cronRepository) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	if r.calls.Add(1) == 1 && r.entered != nil {
		close(r.entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []forge.Issue{{Number: 838, Title: "test"}}, nil
}

func TestScheduleConcurrentAndLiveConfirmation(t *testing.T) {
	e, f := liveHarness(t)
	repo := &cronRepository{recorder: f}
	e.forge = repo
	req := scheduleRequest("issue", "* * * * *")
	if _, err := e.UpdateSchedule(req); err == nil {
		t.Fatal("unconfirmed live create")
	}
	id := testSchedule(t, e, "issue", "* * * * *")
	if _, err := e.UpdateSchedule(ScheduleCommand{ID: id, Action: "disable"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.UpdateSchedule(ScheduleCommand{ID: id, Action: "enable"}); err == nil {
		t.Fatal("unconfirmed live enable")
	}
	if _, err := e.UpdateSchedule(ScheduleCommand{ID: id, Action: "enable", ConfirmLive: true}); err != nil {
		t.Fatal(err)
	}
	at := scheduleMinute()
	testSchedule(t, e, "issue", fmt.Sprintf("%d * * * *", at.Minute()))
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() { defer wg.Done(); tick(e, t.Context(), at) }()
	}
	wg.Wait()
	if repo.calls.Load() != 1 || len(e.db.Tasks) != 2 || e.db.Schedules[1].LastStatus != "coalesced" {
		t.Fatal("duplicate scan", repo.calls.Load(), e.db.Schedules)
	}
	tick(e, t.Context(), at.Add(-time.Minute))
	if repo.calls.Load() != 1 {
		t.Fatal("backfilled an older minute")
	}
}

func TestScheduleDisableCancelsScan(t *testing.T) {
	e, f := liveHarness(t)
	repo := &cronRepository{recorder: f, entered: make(chan struct{})}
	e.forge = repo
	id := testSchedule(t, e, "issue", "* * * * *")
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); tick(e, ctx, scheduleMinute()) }()
	select {
	case <-repo.entered:
	case <-ctx.Done():
		t.Fatal("scan did not start")
	}
	if _, err := e.UpdateSchedule(ScheduleCommand{Action: "remove", ID: id}); err == nil {
		t.Fatal("removed running schedule")
	}
	if _, err := e.UpdateSchedule(ScheduleCommand{Action: "disable", ID: id}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("scan did not stop")
	}
	if len(e.db.Tasks) != 1 || e.db.Schedules[0].LastStatus != "cancelled" || e.db.Schedules[0].LastAddedKnown {
		t.Fatal("cancel did not reach scan", e.db.Schedules)
	}
}

func TestScheduleCountMarkerValidation(t *testing.T) {
	e := offline(t)
	testSchedule(t, e, "todo", "* * * * *")
	s := &e.db.Schedules[0]
	for _, schema := range []int{9, 10} {
		e.db.Schema = schema
		for _, status := range []string{"", "running", "interrupted", "ok", "failed", "cancelled", "unavailable", "coalesced"} {
			s.LastStatus = status
			if status != "" {
				s.LastMinute = scheduleMinute()
			} else {
				s.LastMinute = time.Time{}
			}
			raw := string(encodeCallState(t, e.db))
			if err := CheckState("demo", strings.NewReader(raw)); err != nil || strings.Contains(raw, "last_added_known") {
				t.Fatal("unmarked state lost compatibility", schema, status, err)
			}
			for _, token := range []string{"true", "false", "null", "1", `"true"`, "[]", "{}"} {
				input := strings.Replace(raw, `"schedules":[{`, `"schedules":[{"last_added_known":`+token+",", 1)
				want := token == "true" && schema == 10 && (status == "running" || status == "interrupted")
				if (CheckState("demo", strings.NewReader(input)) == nil) != want {
					t.Fatal("unexpected marker admission", schema, status, token)
				}
			}
		}
	}
}

func TestScheduleCountRequiresExplicitValue(t *testing.T) {
	e := offline(t)
	testSchedule(t, e, "todo", "* * * * *")
	testSchedule(t, e, "duplicate", "* * * * *")
	s := &e.db.Schedules[1]
	s.LastMinute, s.LastStatus, s.LastAddedKnown = scheduleMinute(), "interrupted", true
	raw := string(encodeCallState(t, e.db))
	if err := CheckState("demo", strings.NewReader(raw)); err != nil {
		t.Fatal("explicit zero should be accepted", err)
	}
	for _, replacement := range []string{"", `"last_added":null,`, `"last_added":-1,`, `"last_added":"0",`} {
		input := strings.Replace(raw, `"last_added":0,"last_added_known":true`, replacement+`"last_added_known":true`, 1)
		if input == raw || CheckState("demo", strings.NewReader(input)) == nil {
			t.Fatal("verified count must be explicit and nonnegative", replacement)
		}
	}
	s.LastMinute = time.Time{}
	if CheckState("demo", bytes.NewReader(encodeCallState(t, e.db))) == nil {
		t.Fatal("verified count cannot be detached from its minute")
	}
}

func TestScheduleCountMarkerLifecycle(t *testing.T) {
	for _, next := range []string{"ok", "unavailable", "coalesced", "already-claimed"} {
		t.Run(next, func(t *testing.T) {
			e, rec := liveHarness(t)
			at := scheduleMinute().Add(time.Minute)
			if next == "coalesced" || next == "already-claimed" {
				testSchedule(t, e, "issue", fmt.Sprintf("%d * * * *", at.Minute()))
			}
			id := testSchedule(t, e, "issue", "* * * * *")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.forge = &scheduleDailyRace{recorder: rec, consume: cancel}
			e.executeSchedule(ctx, id, at.Add(-time.Minute))
			s := &e.db.Schedules[e.scheduleIndex(id)]
			if s.LastStatus != "interrupted" || !s.LastAddedKnown || !bytes.Contains(callSnapshot(t, e), []byte(`"last_added_known":true`)) {
				t.Fatal("interruption did not retain a verified count", s)
			}
			e.forge = rec
			want := next
			switch next {
			case "unavailable":
				e.cfg.Disabled = []string{s.Repo}
			case "already-claimed":
				e.db.Schedules[0].LastMinute, e.db.Schedules[0].LastStatus = at, "ok"
				want = "coalesced"
			}
			tick(e, t.Context(), at)
			s = &e.db.Schedules[e.scheduleIndex(id)]
			if s.LastStatus != want || s.LastAddedKnown || bytes.Contains(callSnapshot(t, e), []byte("last_added_known")) {
				t.Fatal("finished or skipped minute retained a marker", s)
			}
		})
	}
}

func TestScheduleValidationAndFault(t *testing.T) {
	e := offline(t)
	for i := range maxSchedules {
		testSchedule(t, e, "todo", fmt.Sprintf("%d * * * *", i))
	}
	if _, err := e.UpdateSchedule(scheduleRequest("todo", "59 * * * *")); err == nil {
		t.Fatal("exceeded schedule cap")
	}
	original := e.db.Schedules[0]
	e.db.Schedules[0].Cron = "* 26 30 2 *"
	raw, err := json.Marshal(e.db)
	if err != nil || CheckState("demo", bytes.NewReader(raw)) == nil {
		t.Fatal("backup accepted invalid cron", err)
	}
	e.db.Schedules[0] = original
	e.path = filepath.Join(e.cfg.Data, "missing", "state.json")
	tick(e, t.Context(), scheduleMinute().Truncate(time.Hour).Add(time.Hour))
	if len(e.db.Tasks) != 0 || e.fault == nil || e.db.Schedules[0].LastStatus != "" {
		t.Fatal("ran despite failed claim")
	}
}

func TestScheduleStopAndNoCatchup(t *testing.T) {
	e := offline(t)
	testSchedule(t, e, "todo", "* * * * *")
	testSchedule(t, e, "duplicate", "* * * * *")
	at := scheduleMinute()
	n := 0
	e.tickSchedules(t.Context(), func() time.Time {
		n++
		if n > 2 {
			return at.Add(time.Minute)
		}
		return at
	})
	if len(e.db.Tasks) != 1 || !e.db.Schedules[1].LastMinute.IsZero() {
		t.Fatal("caught up on a missed minute")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.runSchedules(ctx) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal(ctx.Err())
	}
}
