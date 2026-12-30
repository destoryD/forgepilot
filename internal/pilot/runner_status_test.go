package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type testRunnerFailure string

func (testRunnerFailure) Error() string          { return "private-probe-diagnostic" }
func (r testRunnerFailure) RunnerReason() string { return string(r) }

func TestRunnerStatusTransitions(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"workers":5}`)
	before := e.RunnerStatus()
	if before.Mode != "live" || before.Kind != "local" || before.Status != "unconfigured" ||
		!before.Ready || before.Paused || before.StorageFault || before.Checks != 0 || before.LatencyMS != nil ||
		before.StartedAt != e.started || before.Workers != 5 || before.Slots != 2 || before.CPU != 2 ||
		before.MemoryMiB != 1024 || before.PIDs != 256 || before.RequiredImages != 1 {
		t.Fatal("incorrect deployment defaults or current scheduler limits", before)
	}
	snapshot := callSnapshot(t, e)
	tag, wait := e.Changes()
	var response error
	e.SetLocalDockerProbe(func(context.Context) error { return response })
	pending := e.RunnerStatus()
	if pending.Kind != "local" || pending.Status != "pending" || pending.Ready || pending.Ready != e.Ready() ||
		!pending.CheckedAt.IsZero() || !pending.ChangedAt.IsZero() || pending.LatencyMS != nil || pending.Reason != "" {
		t.Fatal("pending probe manufactured an observation", pending)
	}
	var first time.Time
	for i, code := range []string{"daemon", "cpu", "image", "timeout", "unreachable", "unknown", "private-unexpected-value", "ordinary"} {
		response = fmt.Errorf("private-wrapper: %w", testRunnerFailure(code))
		if code == "ordinary" {
			response = errors.New("daemon")
		}
		e.checkRunner(t.Context())
		got := e.RunnerStatus()
		want := code
		if i >= 6 {
			want = "unknown"
		}
		if i == 0 {
			first = got.CheckedAt
		}
		if got.Status != "unavailable" || got.Ready || got.Ready != e.Ready() || got.Reason != want ||
			got.Checks != i+1 || got.FailedChecks != i+1 || got.ConsecutiveFailures != i+1 ||
			got.CheckedAt.IsZero() || got.ChangedAt != first || got.LatencyMS == nil || *got.LatencyMS < 0 {
			t.Fatal("invalid failure observation", got)
		}
		raw, err := json.Marshal(got)
		if err != nil || bytes.Contains(raw, []byte("private-")) {
			t.Fatal("adapter diagnostics exposed", err)
		}
	}
	if e.step(t.Context()) || len(f.requested) != 0 {
		t.Fatal("unavailable runner admitted work")
	}
	response = nil
	e.checkRunner(t.Context())
	ok := e.RunnerStatus()
	if ok.Status != "ready" || !ok.Ready || ok.Reason != "" || ok.Checks != 9 || ok.FailedChecks != 8 ||
		ok.ConsecutiveFailures != 0 || ok.ChangedAt != ok.CheckedAt || ok.LatencyMS == nil {
		t.Fatal("runner did not recover", ok)
	}
	*ok.LatencyMS = -1
	if *e.RunnerStatus().LatencyMS < 0 {
		t.Fatal("snapshot aliased mutable probe state")
	}
	e.checkRunner(t.Context())
	if got := e.RunnerStatus(); got.Checks != 10 || got.ChangedAt != ok.ChangedAt || got.CheckedAt.Before(ok.CheckedAt) {
		t.Fatal("unchanged readiness reset the transition time")
	}
	if current, ch := e.Changes(); current != tag || ch != wait || !bytes.Equal(snapshot, callSnapshot(t, e)) {
		t.Fatal("probe samples changed task cursors or persistent state")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if got := e.RunnerStatus(); !got.Paused || !got.Ready || got.Status != "ready" {
		t.Fatal("manual pause changed readiness")
	}
	e.fault = errors.New("private-storage-fault")
	if got := e.RunnerStatus(); !got.StorageFault || got.Ready || got.Ready != e.Ready() ||
		got.Status != "ready" || got.FailedChecks != 8 || got.Reason != "" {
		t.Fatal("storage fault misreported as a runner failure")
	}
	e.fault = nil
	x := reopenPublication(t, e, f, f)
	x.SetLocalDockerProbe(func(context.Context) error { return nil })
	if got := x.RunnerStatus(); got.Checks != 0 || got.Status != "pending" || !got.Paused || got.Slots != 2 ||
		got.Workers != 5 || got.StartedAt != x.started || got.LatencyMS != nil || !got.ChangedAt.IsZero() {
		t.Fatal("restart retained old probe observations", got)
	}
}

func TestRunnerStatusWorkCounts(t *testing.T) {
	e, _ := liveHarness(t)
	for _, title := range []string{"later", "held"} {
		if err := e.Create("demo/checkout", title, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Action(e.db.Tasks[0].ID, "pause"); err != nil {
		t.Fatal(err)
	}
	e.db.Tasks[1].Next = now().Add(time.Hour)
	ctx, job := callJob(t, e)
	if err := e.stage(ctx, job.ID, "testing", "test", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if got := e.RunnerStatus(); got.Queued != 1 || got.Held != 1 || got.Active != 1 || got.Testing != 1 || !got.Paused {
		t.Fatal("queue, holds and testing were not independent", got)
	}
	e.planCancel = func() {}
	if got := e.RunnerStatus(); got.Active != 2 || got.Active != e.Metrics().Active || got.Testing != 1 {
		t.Fatal("planner missing from active worker count", got)
	}
}

func TestRunnerStatusInFlightProbeReplacement(t *testing.T) {
	e, _ := liveHarness(t)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e.SetLocalDockerProbe(func(ctx context.Context) error {
		close(entered)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return testRunnerFailure("daemon")
		}
	})
	go func() { defer close(done); e.checkRunner(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("probe never started")
	}
	if got := e.RunnerStatus(); got.Kind != "local" || got.Status != "pending" {
		t.Fatal(got)
	}
	e.SetRunnerProbe(func(context.Context) error { return nil })
	e.checkRunner(t.Context())
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("probe never returned")
	}
	if got := e.RunnerStatus(); got.Kind != "sidecar" || got.Status != "ready" || !got.Ready ||
		got.Checks != 1 || got.FailedChecks != 0 || got.Reason != "" {
		t.Fatal("replaced runner overwrote current observation", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.SetRunnerProbe(func(context.Context) error { cancel(); return testRunnerFailure("image") })
	e.checkRunner(ctx)
	if got := e.RunnerStatus(); got.Status != "pending" || got.Checks != 0 || got.LatencyMS != nil {
		t.Fatal("shutdown produced a false observation", got)
	}
	e.SetRunnerProbe(nil)
	e.checkRunner(t.Context())
	if got := e.RunnerStatus(); got.Status != "unconfigured" || !got.Ready || got.Checks != 0 {
		t.Fatal(got)
	}
}

func TestRunnerStatusConcurrentChecks(t *testing.T) {
	e, _ := liveHarness(t)
	e.SetRunnerProbe(func(context.Context) error { return testRunnerFailure("image") })
	const readers = 6
	var wg sync.WaitGroup
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				e.checkRunner(t.Context())
				got := e.RunnerStatus()
				if got.Ready || got.Status != "unavailable" || got.Checks != got.FailedChecks ||
					got.Checks != got.ConsecutiveFailures || got.Reason != "image" || got.LatencyMS == nil || *got.LatencyMS < 0 {
					t.Error("inconsistent runner snapshot")
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := e.RunnerStatus(); got.Checks != readers*50 {
		t.Fatal("lost observations", got.Checks)
	}
}
