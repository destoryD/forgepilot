package pilot

import (
	"context"
	"errors"
	"testing"
)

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
