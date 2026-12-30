package pilot

import (
	"context"
	"errors"
	"testing"
)

func TestMetricsRunnerObservations(t *testing.T) {
	e, _ := liveHarness(t)
	tag, wait := e.Changes()
	var calls int
	var failure error
	probe := func(context.Context) error {
		calls++
		return failure
	}
	absent := func(engine *Engine) {
		t.Helper()
		m := engine.Metrics()
		if m.RunnerChecks != 0 || m.RunnerFailedChecks != 0 || m.RunnerConsecutiveFailures != 0 ||
			m.RunnerLastCheckSeconds != 0 || m.RunnerLastChangeSeconds != 0 || m.RunnerLastCheckDurationSeconds != 0 {
			t.Fatal("unobserved or simulated runner produced samples")
		}
	}
	absent(e)
	e.SetLocalDockerProbe(probe)
	absent(e)
	if calls != 0 {
		t.Fatal("scrape invoked the probe")
	}
	for i, row := range []struct {
		down                bool
		failed, consecutive int
		ms                  int64
	}{{true, 1, 1, 0}, {true, 2, 2, 7}, {false, 2, 0, 1234}, {false, 2, 0, 20}, {true, 3, 1, 300}} {
		failure = nil
		if row.down {
			failure = errors.New("private-diagnostic")
		}
		e.checkRunner(t.Context())
		// Deterministic subsecond, whole-second and zero-latency observations.
		e.runnerProbe.latencyMS = row.ms
		s := e.RunnerStatus()
		m := e.Metrics()
		if m.RunnerConfigured || m.RunnerDown != row.down || m.Ready != s.Ready ||
			m.RunnerChecks != i+1 || m.RunnerFailedChecks != row.failed || m.RunnerConsecutiveFailures != row.consecutive ||
			m.RunnerLastCheckSeconds != s.CheckedAt.Unix() || m.RunnerLastChangeSeconds != s.ChangedAt.Unix() ||
			m.RunnerLastCheckDurationSeconds != float64(row.ms)/1000 || calls != i+1 {
			t.Fatal("local runner samples did not match the API", i)
		}
	}
	e.SetRunnerProbe(probe)
	absent(e)
	failure = nil
	e.checkRunner(t.Context())
	e.fault = errors.New("private-storage-fault")
	got := e.Metrics()
	if !got.RunnerConfigured || got.RunnerDown || got.Ready || !got.StorageFault ||
		got.RunnerChecks != 1 || got.RunnerFailedChecks != 0 || got.RunnerConsecutiveFailures != 0 {
		t.Fatal("sidecar counters inherited old checks or included a storage failure")
	}
	if latest, ch := e.Changes(); latest != tag || ch != wait {
		t.Fatal("runner scrape invalidated task cursors")
	}
	demo := offline(t)
	demo.SetRunnerProbe(probe)
	demo.checkRunner(t.Context())
	absent(demo)
}
