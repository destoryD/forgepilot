package agent

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Retain no upstream header text. Both IsTransient and the key pool use the
// original status; the optional deadline applies only to reusing this key.
type retryAfter struct{ until time.Time }

const rateLimited = statusError(http.StatusTooManyRequests)

func (e *retryAfter) Error() string { return rateLimited.Error() }
func (e *retryAfter) Unwrap() error { return rateLimited }

func rejection429(header string) error {
	raw := strings.TrimSpace(header)
	if raw != "" && strings.Trim(raw, "0123456789") == "" {
		// Even the 32-bit maximum exceeds every permitted request timeout.
		// An overflowing value must not turn into permission to retry early.
		n, _ := strconv.ParseUint(raw, 10, 32)
		return &retryAfter{time.Now().Add(time.Duration(n) * time.Second)}
	}
	if until, err := http.ParseTime(raw); err == nil {
		return &retryAfter{until}
	}
	return rateLimited
}

func retryWait(p Profile, done RetryCount, err error, now time.Time) time.Duration {
	delay := time.Duration(p.InitialRetrySeconds()<<done) * time.Second
	var limit *retryAfter
	if errors.As(err, &limit) {
		delay = max(delay, limit.until.Sub(now))
	}
	return delay
}

// The outer logical call retains its deadline, seat, budget and durable
// intent. Never spend the remaining timeout on a retry that cannot start.
func waitForRetry(ctx context.Context, p Profile, done RetryCount, err error) bool {
	now := time.Now()
	delay := retryWait(p, done, err, now)
	deadline, hasDeadline := ctx.Deadline()
	if ctx.Err() != nil || hasDeadline && !now.Add(delay).Before(deadline) {
		return false
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil && (!hasDeadline || time.Now().Before(deadline))
	}
}
