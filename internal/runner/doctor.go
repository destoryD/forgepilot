package runner

import (
	"context"
	"errors"
	"time"

	"forgepilot/internal/pilot"
)

// Doctor is only for the one-shot deployment CLI. Serve shares the bounded
// startup check. Ordinary readiness and CheckDeployment probe just once.
func Doctor(ctx context.Context, c pilot.Config) error {
	return Sidecar{}.Doctor(ctx, c)
}

func (sidecar Sidecar) Doctor(ctx context.Context, c pilot.Config) error {
	if c.Mode != "live" {
		return errors.New("runner requires live configuration")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := doctorChecks(ctx, checkTimeout, sidecar.service(c).check); err != nil {
		return &probeError{dockerReason(err), err}
	}
	return nil
}

func doctorChecks(ctx context.Context, timeout time.Duration, check func(context.Context) error) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		probe, cancel := context.WithTimeout(ctx, timeout)
		// Run the entire CPU and image check synchronously. checkDocker's
		// cmd.Run waits for the CLI to exit, including after a timeout.
		err := check(probe)
		probeErr := probe.Err()
		cancel()
		if stopped := ctx.Err(); stopped != nil {
			return stopped
		}
		// Both checks return context errors directly. Never interpret
		// a daemon failure or a timeout-like diagnostic as our deadline.
		if err == nil {
			return probeErr
		}
		if attempt != 0 || probeErr != context.DeadlineExceeded || err != context.DeadlineExceeded {
			return err
		}
	}
}
