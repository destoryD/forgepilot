package forge

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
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
			var observed []time.Time
			c.SetRateLimitWindow(time.Time{}, func(until time.Time) { observed = append(observed, until) })
			notice, err := c.observeLimit(&http.Response{StatusCode: tc.status, Header: h, Body: body}, now)
			notice.notify()
			want := time.Time{}
			if tc.wait != 0 {
				want = now.Add(tc.wait * time.Second)
			}
			if !c.limits.until.Equal(want) || (err != nil) != (tc.status >= 400 && tc.wait != 0) {
				t.Fatalf("cooldown=%v want=%v, error=%v", c.limits.until, want, err)
			}
			if want.IsZero() && len(observed) != 0 || !want.IsZero() && (len(observed) != 1 || observed[0] != want) {
				t.Fatalf("notices=%v want=%v", observed, want)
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
	var notices []time.Time
	c.SetRateLimitWindow(time.Time{}, func(until time.Time) { notices = append(notices, until) })
	observe := func(resp *http.Response, at time.Time) {
		notice, _ := c.observeLimit(resp, at)
		notice.notify()
	}
	observe(r, now)
	observe(r, now.Add(time.Minute))
	until := now.Add(3 * time.Minute)
	if !c.limits.until.Equal(until) {
		t.Fatal("missing exponential backoff")
	}
	r.Header.Set("Retry-After", "2")
	observe(r, now.Add(61*time.Second))
	observe(&http.Response{StatusCode: 200}, now.Add(62*time.Second))
	if !c.limits.until.Equal(until) {
		t.Fatal("in-flight response shortened cooldown")
	}
	observe(&http.Response{StatusCode: 200}, until)
	r.Header.Del("Retry-After")
	observe(r, until)
	if !c.limits.until.Equal(until.Add(time.Minute)) {
		t.Fatal("did not reset fallback after success")
	}
	if !slices.Equal(notices, []time.Time{now.Add(time.Minute), until, until.Add(time.Minute)}) {
		t.Fatal("unexpected backoff notices", notices)
	}
}

func TestRateLimitWindowRestoreAndDetach(t *testing.T) {
	c := fakeGitHub(t, func(http.ResponseWriter, *http.Request) { t.Fatal("request during cooldown") })
	now := time.Now().UTC()
	first := now.Add(3 * time.Minute)
	c.SetRateLimitWindow(first.In(time.FixedZone("local", 8*3600)), func(time.Time) { t.Fatal("obsolete callback") })
	var notices []time.Time
	c.SetRateLimitWindow(now.Add(time.Minute), func(until time.Time) { notices = append(notices, until) })
	var limited *RateLimitError
	if err := c.api(t.Context(), "GET", "/private", nil, nil); !errors.As(err, &limited) || limited.RetryAt != first || len(notices) != 0 {
		t.Fatal("binding changed or re-emitted the restored deadline", err, notices)
	}
	for _, seconds := range []int{60, 180, 240, 240, 180} {
		resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {strconv.Itoa(seconds)}}}
		notice, _ := c.observeLimit(resp, now)
		notice.notify()
	}
	c.SetRateLimitWindow(time.Time{}, nil)
	later := now.Add(4 * time.Minute)
	if !errors.As(c.RateLimit(), &limited) || limited.RetryAt != later {
		t.Fatal("detach cleared the window")
	}
	notice, _ := c.observeLimit(&http.Response{StatusCode: 429}, later)
	notice.notify()
	if !slices.Equal(notices, []time.Time{later}) || !errors.As(c.RateLimit(), &limited) || limited.RetryAt != later.Add(time.Minute) {
		t.Fatal("unexpected notification or window after detach", notices, limited)
	}
}

func TestRateLimitWindowWriteResponse(t *testing.T) {
	for _, status := range []int{201, 429} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			until := time.Now().UTC().Truncate(time.Second).Add(3 * time.Minute)
			var writes, notices int
			c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				writes++
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(until.Unix(), 10))
				w.WriteHeader(status)
				fmt.Fprint(w, `{"number":7,"message":"private"}`)
			})
			var reply struct{ Number int }
			c.SetRateLimitWindow(time.Time{}, func(deadline time.Time) {
				notices++
				var limit *RateLimitError
				if deadline != until || !errors.As(c.RateLimit(), &limit) || limit.RetryAt != until || status == 201 && reply.Number != 7 {
					t.Error("notice ran before the deadline or write result was known")
				}
				panic("private observer error")
			})
			err := c.api(t.Context(), "POST", "/private", struct{}{}, &reply)
			if status == 201 && (err != nil || reply.Number != 7) || status == 429 && (!errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), "private")) {
				t.Fatal("observer changed the write result", err, reply)
			}
			if !errors.Is(c.api(t.Context(), "GET", "/private", nil, nil), ErrRateLimited) || writes != 1 || notices != 1 {
				t.Fatal("replayed request or notification", writes, notices)
			}
		})
	}
}

type archiveRoundTrip func(*http.Request) (*http.Response, error)

func (f archiveRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type archiveBody struct {
	io.Reader
	closed bool
}

func (b *archiveBody) Close() error {
	b.closed = true
	return nil
}

func TestRateLimitArchiveRedirect(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		finalStatus, finalMinutes int
	}{
		{"redirect only", 200, 0},
		{"earlier download reset", 200, 2},
		{"later download reset", 200, 7},
		{"shorter download limit", 429, 2},
		{"download limited", 429, 7},
		{"download interrupted", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().UTC().Truncate(time.Second)
			deadline := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
			header := func(minutes int) http.Header {
				h := http.Header{}
				if minutes > 0 {
					h.Set("X-RateLimit-Remaining", "0")
					h.Set("X-RateLimit-Reset", strconv.FormatInt(deadline(minutes).Unix(), 10))
				}
				return h
			}
			var requests int
			redirect := &archiveBody{Reader: strings.NewReader("")}
			download := &archiveBody{Reader: strings.NewReader("archive")}
			c := &Client{Token: "test"}
			c.transport = archiveRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					h := header(5)
					h.Set("Location", "https://codeload.github.com/a/b/zip?token=private")
					return &http.Response{StatusCode: http.StatusFound, Header: h, Body: redirect}, nil
				}
				if requests != 2 || r.URL.Host != "codeload.github.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
					t.Fatal("unexpected archive request")
				}
				if !errors.Is(c.RateLimit(), ErrRateLimited) {
					t.Error("other requests remain unprotected during download")
				}
				if tc.finalStatus == 0 {
					return nil, errors.New("private transport detail")
				}
				return &http.Response{StatusCode: tc.finalStatus, Header: header(tc.finalMinutes), Body: download}, nil
			})
			var notices []time.Time
			c.SetRateLimitWindow(time.Time{}, func(until time.Time) {
				if !redirect.closed || tc.finalStatus != 0 && !download.closed {
					t.Error("callback before response close")
				}
				notices = append(notices, until)
			})
			var data []byte
			err := c.api(t.Context(), "GET", "/repos/a/b/zipball/main", nil, &data)
			want := deadline(max(5, tc.finalMinutes))
			var limit *RateLimitError
			if tc.finalStatus == 200 && (err != nil || string(data) != "archive") ||
				tc.finalStatus == 429 && (!errors.As(err, &limit) || !limit.RetryAt.Equal(want)) ||
				tc.finalStatus == 0 && (err == nil || errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), "private")) {
				t.Fatal("changed download result", err)
			}
			if !errors.As(c.RateLimit(), &limit) || !limit.RetryAt.Equal(want) || len(notices) != 1 || !notices[0].Equal(want) {
				t.Fatalf("window=%v notices=%v want=%v", limit, notices, want)
			}
			if err := c.CheckBranch(t.Context(), "a/b", "main"); !errors.Is(err, ErrRateLimited) || requests != 2 {
				t.Fatal("request escaped cooldown", err)
			}
		})
	}
}

func TestRateLimitWindowAppToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	c := &Client{AppID: "7", InstallationID: "8", PrivateKey: string(block)}
	var requests, notices int
	c.transport = localTransport(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "POST" || r.URL.Path != "/app/installations/8/access_tokens" {
			t.Fatal("unexpected request")
		}
		w.Header().Set("X-RateLimit-Remaining", "0")
		fmt.Fprintf(w, `{"token":"issued","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	})
	c.SetRateLimitWindow(time.Time{}, func(time.Time) {
		notices++
		if !c.mu.TryLock() {
			t.Fatal("notification held the credential mutex")
		}
		c.mu.Unlock()
		if !errors.Is(c.RateLimit(), ErrRateLimited) || c.cached != "issued" {
			t.Fatal("notification preceded the token or cooldown")
		}
	})
	if err := c.api(t.Context(), "GET", "/private", nil, nil); !errors.Is(err, ErrRateLimited) || requests != 1 || notices != 1 {
		t.Fatal("installation request ignored the cooldown", err, requests, notices)
	}
}

func TestRateLimitWindowConcurrent(t *testing.T) {
	c := &Client{}
	now := time.Now().UTC()
	seen := sync.Map{}
	c.SetRateLimitWindow(time.Time{}, func(until time.Time) {
		var active *RateLimitError
		if !errors.As(c.RateLimit(), &active) || active.RetryAt.Before(until) {
			t.Error("stale current window")
		}
		if _, exists := seen.LoadOrStore(until, true); exists {
			t.Error("repeated notice", until)
		}
	})
	// Two older responses arrive first, but their callbacks finish last.
	one, _ := c.observeLimit(&http.Response{StatusCode: 429}, now)
	two, _ := c.observeLimit(&http.Response{StatusCode: 429}, now.Add(time.Minute))
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {strconv.Itoa(200 + i%10)}}}
			n, _ := c.observeLimit(resp, now)
			n.notify()
		}()
	}
	wg.Wait()
	two.notify()
	one.notify()
	last := now.Add(209 * time.Second)
	for _, want := range []time.Time{now.Add(time.Minute), now.Add(3 * time.Minute), last} {
		if _, ok := seen.Load(want); !ok {
			t.Fatal("missing deadline", want)
		}
	}
	var limited *RateLimitError
	if !errors.As(c.RateLimit(), &limited) || limited.RetryAt != last {
		t.Fatal("late observation shortened the deadline")
	}
}
