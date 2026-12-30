package pilot

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRunnerProbeBudgetAndParentCancellation(t *testing.T) {
	e, _ := liveHarness(t)
	e.SetRunnerProbe(func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 5*time.Second || time.Until(deadline) > RunnerProbeTimeout {
			t.Fatal("probe must leave room for runner transport")
		}
		return nil
	})
	e.checkRunner(t.Context())
	if !e.Ready() {
		t.Fatal("successful probe did not unblock the scheduler")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancel()
	e.checkRunner(ctx)
	if !e.Ready() {
		t.Fatal("shutdown changed the last readiness observation")
	}
}

func TestLocalDockerProbeGate(t *testing.T) {
	e, f := liveHarness(t)
	fail := errors.New("missing image")
	e.SetLocalDockerProbe(func(context.Context) error { return fail })
	if e.Ready() || e.Metrics().RunnerConfigured || e.Settings(true).Runtime.Runner != "本机 Docker" {
		t.Fatal("local Docker did not start pending or was mistaken for a sidecar")
	}
	e.checkRunner(t.Context())
	if !e.Metrics().RunnerDown || e.step(t.Context()) || len(f.requested) != 0 || e.db.Tasks[0].Attempt != 0 {
		t.Fatal("local Docker failure consumed an attempt")
	}
	fail = nil
	e.checkRunner(t.Context())
	if !e.Ready() || e.Metrics().RunnerDown || !e.step(t.Context()) {
		t.Fatal("local Docker recovery did not resume scheduling")
	}
	e.SetRunnerProbe(func(context.Context) error { return nil })
	if !e.Metrics().RunnerConfigured || e.Settings(true).Runtime.Runner != "独立 Docker 执行器" {
		t.Fatal("independent runner misidentified")
	}
}

func TestReadinessBlocksDispatch(t *testing.T) {
	e, f := liveHarness(t)
	var down = errors.New("unreachable")
	e.SetRunnerProbe(func(context.Context) error { return down })
	ctx := t.Context()
	e.checkRunner(ctx)
	if e.Ready() || e.step(ctx) || len(f.requested) > 0 || e.db.Tasks[0].Attempt != 0 {
		t.Fatal("unavailable runner consumed an attempt")
	}
	down = nil
	e.checkRunner(ctx)
	if !e.Ready() || !e.step(ctx) || len(f.publications) != 1 {
		t.Fatal("scheduler did not recover")
	}
	e.Pause(true)
	if !e.Ready() {
		t.Fatal("manual pause must not trigger a health failure")
	}
	e.fault = errors.New("broken storage")
	if e.Ready() {
		t.Fatal("broken store reported ready")
	}
}
