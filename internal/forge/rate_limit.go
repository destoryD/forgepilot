package forge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrRateLimited = errors.New("GitHub API 限流")

// RateLimitError is safe to surface. Never include the response, URL or token.
type RateLimitError struct {
	RetryAt time.Time
}

func (e *RateLimitError) Error() string {
	return ErrRateLimited.Error() + "，请在 " + e.RetryAt.UTC().Format(time.RFC3339Nano) + " 后重试"
}
func (*RateLimitError) Unwrap() error { return ErrRateLimited }

// The credential mutex can be held during an installation-token request.
// Use an independent lock and never hold it across a network operation.
type rateWindow struct {
	mu      sync.Mutex
	until   time.Time
	backoff time.Duration
}

// RateLimit checks the shared deadline locally, without waiting or probing GitHub.
func (c *Client) RateLimit() error {
	w := &c.limits
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Now().Before(w.until) {
		return &RateLimitError{RetryAt: w.until}
	}
	return nil
}

func rateMessage(body io.Reader) bool {
	var v struct{ Message string }
	if json.NewDecoder(io.LimitReader(body, 4096)).Decode(&v) != nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(v.Message))
	return strings.HasPrefix(msg, "api rate limit exceeded") || strings.HasPrefix(msg, "you have exceeded a secondary rate limit") ||
		strings.HasPrefix(msg, "secondary rate limit exceeded")
}

// https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit
// Reset is present even on ordinary permission failures. Only use it when
// the primary bucket is empty. Respect both deadlines if both limits apply.
func (c *Client) observeLimit(resp *http.Response, now time.Time) error {
	ok := resp.StatusCode/100 == 2
	if !ok && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusForbidden {
		return nil
	}
	var until time.Time
	if raw := strings.TrimSpace(resp.Header.Get("Retry-After")); !ok && raw != "" {
		if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil && seconds > 0 {
			until = now.Add(time.Duration(seconds) * time.Second)
		} else if date, err := http.ParseTime(raw); err == nil && date.After(now) {
			until = date
		}
	}
	empty := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
	if empty {
		raw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset"))
		if epoch, err := strconv.ParseUint(raw, 10, 32); err == nil {
			if reset := time.Unix(int64(epoch), 0); reset.After(now) && reset.After(until) {
				until = reset
			}
		}
	}
	if resp.StatusCode == http.StatusForbidden && !empty && until.IsZero() && !rateMessage(resp.Body) {
		return nil
	}
	w := &c.limits
	w.mu.Lock()
	defer w.mu.Unlock()
	if ok && !empty {
		if !now.Before(w.until) {
			w.backoff = 0
		}
		return nil
	}
	if until.IsZero() {
		// One backoff increase per expired window, not per concurrent worker.
		if !now.Before(w.until) {
			w.backoff = min(time.Hour, max(time.Minute, 2*w.backoff))
			until = now.Add(w.backoff)
		} else {
			until = now.Add(time.Minute)
		}
	}
	if until.After(w.until) {
		w.until = until.UTC()
	}
	if ok {
		// This response spent the last request. Preserve its full result.
		return nil
	}
	return &RateLimitError{RetryAt: w.until}
}
