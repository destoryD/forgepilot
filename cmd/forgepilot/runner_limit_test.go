package main

import (
	"context"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Signal when a waiting invocation has evaluated the cancellation case.
// This lets us cancel under contention without relying on a sleep.
type runnerWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c runnerWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestDeploymentTesterSlots(t *testing.T) {
	for _, backend := range []string{"local", "sidecar"} {
		for _, tc := range []struct {
			name    string
			sandbox *agent.Sandbox
			want    int
		}{
			{"default", nil, 2},
			{"zero", &agent.Sandbox{CPU: 1}, 2},
			{"smaller", &agent.Sandbox{Slots: 1}, 1},
			{"larger", &agent.Sandbox{Slots: 3}, 3},
		} {
			t.Run(backend+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				entered, release := make(chan string, tc.want+2), make(chan struct{})
				fake := func(name string) pilot.Tester {
					return func(c context.Context, job string, _ []string, _ map[string]string) (string, error) {
						entered <- name + "/" + job
						select {
						case <-release:
							return "ok", nil
						case <-c.Done():
							return "", c.Err()
						}
					}
				}
				var remote pilot.Tester
				if backend == "sidecar" {
					remote = fake("sidecar")
				}
				cfg := pilot.Config{Mode: "live", Workers: 2, Sandbox: tc.sandbox}
				test := deploymentTester(cfg, fake("local"), remote)
				// Online edits to workers cannot change the deployment ceiling.
				cfg.Workers = 16
				if cfg.Sandbox != nil {
					cfg.Sandbox.Slots = 16
				}
				start := func(c context.Context, job string) <-chan error {
					done := make(chan error, 1)
					go func() {
						_, err := test(c, job, nil, nil)
						done <- err
					}()
					return done
				}
				checkEntered := func(job string) {
					t.Helper()
					select {
					case got := <-entered:
						if got != backend+"/"+job {
							t.Fatalf("unexpected invocation %s, wanted %s/%s", got, backend, job)
						}
					case <-ctx.Done():
						t.Fatalf("no slot for %s: %v", job, ctx.Err())
					}
				}
				wait := func(c context.Context, job string) <-chan error {
					t.Helper()
					waiting := make(chan struct{}, 1)
					done := start(runnerWaitContext{c, waiting}, job)
					select {
					case <-waiting:
					case got := <-entered:
						t.Fatalf("exceeded capacity: %s", got)
					case <-ctx.Done():
						t.Fatal("no cancellation point while waiting")
					}
					return done
				}
				var calls []<-chan error
				for range tc.want {
					calls = append(calls, start(ctx, "busy"))
					checkEntered("busy")
				}
				pending, abort := context.WithCancel(ctx)
				defer abort()
				dropped := wait(pending, "cancelled")
				abort()
				if err := <-dropped; err != context.Canceled {
					t.Fatalf("waiting cancellation: %v", err)
				}
				calls = append(calls, wait(ctx, "queued"))
				close(release)
				checkEntered("queued")
				for _, done := range calls {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				if _, err := test(pending, "cancelled", nil, nil); err != context.Canceled || len(entered) != 0 {
					t.Fatalf("cancelled operation reached %s: err=%v", backend, err)
				}
			})
		}
	}
}
