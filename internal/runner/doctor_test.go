package runner

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDoctorFreshCheckAfterTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"recovered", nil},
		{"still-slow", context.DeadlineExceeded},
		{"second-check-failed", ErrSandboxCPU},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const limit = 50 * time.Millisecond
			calls, released := 0, false
			var first context.Context
			err := doctorChecks(t.Context(), limit, func(ctx context.Context) error {
				calls++
				if d, ok := ctx.Deadline(); !ok || time.Until(d) > limit {
					t.Fatal("probe did not receive its own deadline")
				}
				if calls == 1 {
					first = ctx
					<-ctx.Done()
					defer func() { released = true }()
					return ctx.Err()
				}
				if calls != 2 || first == ctx || !released || ctx.Err() != nil {
					t.Fatal("probe replayed too often, overlapped or reused expired context")
				}
				if tc.want == context.DeadlineExceeded {
					<-ctx.Done()
					return ctx.Err()
				}
				return tc.want
			})
			if err != tc.want || calls != 2 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestDoctorNoRetryWithoutOwnTimeout(t *testing.T) {
	for _, want := range []error{nil, ErrDockerUnavailable, ErrSandboxCPU, ErrTestImage, context.Canceled,
		context.DeadlineExceeded, errors.New("unknown failure")} {
		calls := 0
		err := doctorChecks(t.Context(), checkTimeout, func(context.Context) error {
			calls++
			return want
		})
		if err != want || calls != 1 {
			t.Errorf("expected one check returning %v, got %d and %v", want, calls, err)
		}
	}
	// An image or permission failure racing the timer is still conclusive.
	for _, want := range []error{ErrDockerUnavailable, ErrTestImage, context.Canceled} {
		calls := 0
		err := doctorChecks(t.Context(), time.Millisecond, func(ctx context.Context) error {
			calls++
			<-ctx.Done()
			return want
		})
		if err != want || calls != 1 {
			t.Errorf("retried a definitive failure %v: calls=%d err=%v", want, calls, err)
		}
	}
}

func TestDoctorParentStops(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	calls := 0
	err := doctorChecks(ctx, time.Millisecond, func(probe context.Context) error {
		calls++
		<-probe.Done()
		stop() // shutdown while reaping a timed-out CLI
		return probe.Err()
	})
	if err != context.Canceled || calls != 1 {
		t.Fatal("retry after shutdown", calls, err)
	}
	deadline, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	calls = 0
	err = doctorChecks(deadline, checkTimeout, func(probe context.Context) error {
		calls++
		<-probe.Done()
		return probe.Err()
	})
	if err != context.DeadlineExceeded || calls != 1 {
		t.Fatal("retried the parent's deadline", calls, err)
	}
}

func TestDoctorConfigurationAndCancellation(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no Docker daemon or user CLI
	cfg := fixture("local:1")
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := Doctor(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost parent cancellation: %v", err)
	}
	if err := Doctor(t.Context(), cfg); !errors.Is(err, ErrDockerUnavailable) || DeploymentHint(err) == "" {
		t.Fatalf("missing CLI lost deployment hint: %v", err)
	} else {
		wantReason(t, err, "daemon")
	}
	cfg.Workers = 0
	if err := Doctor(t.Context(), cfg); err == nil || DeploymentHint(err) != "" {
		t.Fatal("invalid configuration reached Docker")
	}
}
