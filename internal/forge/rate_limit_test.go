package forge

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimitEvidenceAndDeadlines(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset := strconv.FormatInt(now.Add(3*time.Minute).Unix(), 10)
	for _, tc := range []struct {
		name                      string
		status                    int
		remaining, retry, message string
		wait                      time.Duration
	}{
		{"primary", 403, "0", "", "", 180},
		{"both", 429, "0", "90", "", 180},
		{"longer retry", 429, "0", "240", "", 240},
		{"secondary", 403, "2", "17", "", 17},
		{"date", 429, "", now.Add(87 * time.Second).Format(http.TimeFormat), "", 87},
		{"body", 403, "2", "", "You have exceeded a secondary rate limit. secret", 60},
		{"body primary", 403, "", "", "API rate limit exceeded for IP secret", 60},
		{"bad retry", 429, "2", "18446744073709551615", "secret", 60},
		{"permissions", 403, "3", "", "Resource not accessible by integration", 0},
		{"invalid retry", 403, "", "nonsense", "secret", 0},
		{"unavailable", 503, "0", "40", "", 0},
		{"last success", 200, "0", "", "", 180},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("Retry-After", tc.retry)
			h.Set("X-RateLimit-Remaining", tc.remaining)
			h.Set("X-RateLimit-Reset", reset)
			body := io.NopCloser(strings.NewReader(fmt.Sprintf(`{"message":%q}`, tc.message)))
			c := &Client{}
			err := c.observeLimit(&http.Response{StatusCode: tc.status, Header: h, Body: body}, now)
			want := time.Time{}
			if tc.wait != 0 {
				want = now.Add(tc.wait * time.Second)
			}
			if !c.limits.until.Equal(want) || (err != nil) != (tc.status >= 400 && tc.wait != 0) {
				t.Fatalf("cooldown=%v want=%v, error=%v", c.limits.until, want, err)
			}
			if err != nil {
				var limit *RateLimitError
				wrapped := fmt.Errorf("wrapped: %w", err)
				if !errors.Is(wrapped, ErrRateLimited) || !errors.As(wrapped, &limit) || !limit.RetryAt.Equal(want) || strings.Contains(err.Error(), "secret") {
					t.Fatalf("unsafe or untyped cooldown %v", err)
				}
			}
		})
	}
}

func TestRateLimitSharedAcrossWorkersNoReplay(t *testing.T) {
	var requests atomic.Int32
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, "[]")
	})
	ctx := t.Context()
	if err := c.api(ctx, "POST", "/private/write", struct{}{}, nil); !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				// A request already in flight can finish after the first 429.
				c.observeLimit(&http.Response{StatusCode: 429}, time.Now())
			}
			if _, err := c.Issues(ctx, "other/repo", "label"); !errors.Is(err, ErrRateLimited) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if requests.Load() != 1 {
		t.Fatalf("sent %d requests", requests.Load())
	}
	// Expire the window without sleeping. No request is replayed by expiry.
	c.limits.until = time.Now().Add(-time.Second)
	if _, err := c.Issues(ctx, "org/repo", "label"); err != nil || requests.Load() != 2 || c.RateLimit() != nil {
		t.Fatal(err)
	}
}

func TestRateLimitOverlappingAndRepeated(t *testing.T) {
	c := &Client{}
	now := time.Now().UTC()
	r := &http.Response{StatusCode: 429, Header: http.Header{}}
	c.observeLimit(r, now)
	c.observeLimit(r, now.Add(time.Minute))
	until := now.Add(3 * time.Minute)
	if !c.limits.until.Equal(until) {
		t.Fatal("missing exponential backoff")
	}
	r.Header.Set("Retry-After", "2")
	c.observeLimit(r, now.Add(61*time.Second))
	c.observeLimit(&http.Response{StatusCode: 200}, now.Add(62*time.Second))
	if !c.limits.until.Equal(until) {
		t.Fatal("in-flight response shortened cooldown")
	}
	c.observeLimit(&http.Response{StatusCode: 200}, until)
	r.Header.Del("Retry-After")
	c.observeLimit(r, until)
	if !c.limits.until.Equal(until.Add(time.Minute)) {
		t.Fatal("did not reset fallback after success")
	}
}
