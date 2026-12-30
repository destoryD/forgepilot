package runner

import (
	"context"
	"errors"
	"net"
	"net/http"
)

// Only fixed reason codes cross the private socket. The original error is
// retained locally for cancellation and the doctor's errors.Is checks.
const reasonHeader = "X-ForgePilot-Runner-Reason"

type probeError struct {
	reason string
	cause  error
}

func (e *probeError) RunnerReason() string { return e.reason }
func (e *probeError) Unwrap() error        { return e.cause }
func (e *probeError) Error() string        { return "runner unavailable" }

func dockerReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrDockerUnavailable):
		return "daemon"
	case errors.Is(err, ErrSandboxCPU):
		return "cpu"
	case errors.Is(err, ErrTestImage):
		return "image"
	}
	return "unknown"
}

func transportFailure(err error) error {
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout():
		return &probeError{"timeout", context.DeadlineExceeded}
	default:
		// HTTP errors can contain the socket path or untrusted response text.
		return &probeError{reason: "unreachable"}
	}
}

func responseReason(res *http.Response) string {
	if values := res.Header.Values(reasonHeader); res.StatusCode == http.StatusServiceUnavailable && len(values) == 1 {
		switch values[0] {
		case "daemon", "cpu", "image", "timeout":
			return values[0]
		}
	}
	return "unknown"
}
