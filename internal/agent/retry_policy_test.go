package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimitRetriesPolicy(t *testing.T) {
	for _, good := range []struct {
		raw            string
		count          RetryCount
		delay, timeout int
	}{
		{`{}`, 0, 0, 180},
		{`{"rate_limit_retries":0,"retry_delay_seconds":0}`, 0, 0, 180},
		{`{"rate_limit_retries":2,"timeout_seconds":7}`, 2, 2, 7},
		{`{"rate_limit_retries":1,"retry_delay_seconds":60}`, 1, 60, 180},
	} {
		var p Profile
		if json.Unmarshal([]byte(good.raw), &p) != nil || p.Validate() != nil || p.RateLimitRetries != good.count || p.InitialRetrySeconds() != good.delay || p.TimeoutSeconds() != good.timeout {
			t.Fatal("policy did not round trip", good.raw)
		}
		b, _ := json.Marshal(p)
		if good.count == 0 && string(b) != "{}" {
			t.Fatal("default changed stored form", string(b))
		}
	}
	for _, f := range []string{"rate_limit_retries", "retry_delay_seconds"} {
		for _, val := range []string{"null", "-1", "1.5", "1e0", "61", "true", `"1"`, "[1]", "{}"} {
			var p Profile
			if json.Unmarshal([]byte(fmt.Sprintf(`{"%s":%s}`, f, val)), &p) == nil {
				t.Fatal("accepted invalid field", f, val)
			}
		}
	}
	for _, p := range []Profile{{RateLimitRetries: 3}, {RateLimitRetries: -1}, {RetryDelaySeconds: 3}, {RateLimitRetries: 2, RetryDelaySeconds: 61}, {RateLimitRetries: 1, RetryDelaySeconds: -1}} {
		if p.Validate() == nil {
			t.Fatal("accepted invalid profile", p)
		}
	}
}

func TestRateLimitRetriesWaitBounds(t *testing.T) {
	p := Profile{RateLimitRetries: 2}
	now := time.Now().UTC().Truncate(time.Second)
	for _, test := range []struct {
		header  string
		attempt RetryCount
		want    time.Duration
	}{
		{"", 0, 2 * time.Second}, {"-1", 1, 4 * time.Second}, {"private-source", 0, 2 * time.Second},
		{now.Add(9 * time.Second).Format(http.TimeFormat), 1, 9 * time.Second},
		{now.Add(-time.Hour).Format(http.TimeFormat), 1, 4 * time.Second},
	} {
		err := rejection429(test.header)
		if !errors.Is(err, rateLimited) || !IsTransient(err) || IsAuthError(err) || err.Error() != "model returned HTTP 429" || retryWait(p, test.attempt, err, now) != test.want {
			t.Fatal("rejection metadata", test.header)
		}
	}
	for _, raw := range []string{"9", strings.Repeat("9", 100)} {
		at := time.Now()
		after := retryWait(p, 0, rejection429(raw), at)
		if after < 9*time.Second {
			t.Fatal("server delay shortened", after)
		}
	}
	var n int
	c := Client{Model: "plan", BaseURL: "https://unused.invalid", Options: Profile{RateLimitRetries: 2, Timeout: 1, RetryDelaySeconds: 1}}
	c.HTTPClient = &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		n++
		res, err := poolReply(429, "private")
		res.Header = http.Header{"Retry-After": {"86400"}}
		return res, err
	})}
	got, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
	if !errors.Is(err, rateLimited) || n != 1 || got.Usage.RateLimitRetries != 0 {
		t.Fatal("deadline exceeded", err, n)
	}
}

func TestRateLimitRetriesOnlyLastCredential(t *testing.T) {
	var keys []string
	var deadlines []time.Time
	const last = "test-last-private"
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		keys = append(keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		d, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("missing deadline")
		}
		deadlines = append(deadlines, d)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "rate_limit_retries") || strings.Contains(string(body), "retry_delay_seconds") {
			t.Fatal("leaked config to model")
		}
		switch len(keys) {
		case 1:
			return poolReply(403, "private")
		case 2:
			return poolReply(401, "private")
		case 3, 4:
			return poolReply(429, "private")
		}
		return poolReply(200, goalBody(`{"advice":"ok"}`))
	}, last)
	c.Options = Profile{RateLimitRetries: 2, RetryDelaySeconds: 1, Timeout: 30}
	start := time.Now()
	got, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
	if err != nil || got.Advice != "ok" || got.Usage.RateLimitRetries != 2 || got.Usage.Input != 92 || got.Usage.Output != 12 ||
		!slices.Equal(keys, []string{testPrimary, testSecondary, last, last, last}) || time.Since(start) < 3*time.Second {
		t.Fatal("unexpected attempts", len(keys), err, got.Usage)
	}
	for _, d := range deadlines {
		if !d.Equal(deadlines[0]) {
			t.Fatal("timeout restarted")
		}
	}
	if c.KeyPool.Health() != (KeyHealth{Total: 3, Preferred: 3, Rejected: 2, Limited: 2, Switches: 2, LastRejected: 2, LastLimited: 3}) {
		t.Fatal("wrong key health", c.KeyPool.Health())
	}
}

func TestRateLimitRetriesOnlyExplicitRefusal(t *testing.T) {
	for _, code := range []int{0, 200, 400, 401, 403, 408, 500, 502, 503} {
		calls := 0
		c := Client{Model: "plan", BaseURL: "https://unused.invalid", Options: Profile{RateLimitRetries: 2, RetryDelaySeconds: 1}}
		c.HTTPClient = &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if code == 0 {
				return nil, errors.New("private")
			}
			return poolReply(code, "invalid")
		})}
		got, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
		if err == nil || calls != 1 || got.Usage.RateLimitRetries != 0 {
			t.Fatal("unexpected retry", code, calls)
		}
	}
	n := 0
	c := Client{Model: "plan", BaseURL: "https://unused.invalid", Options: Profile{RateLimitRetries: 2, RetryDelaySeconds: 1}}
	c.HTTPClient = &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) { n++; return poolReply(429, "private") })}
	if _, err := c.Decompose(t.Context(), GoalBrief{Title: "test"}); !errors.Is(err, rateLimited) || n != 1 {
		t.Fatal("standalone planner retried", err, n)
	}
	if _, err := c.ProbeModels(t.Context()); !errors.Is(err, rateLimited) || n != 2 {
		t.Fatal("probe retried", err, n)
	}
}

func TestRateLimitRetriesCancelWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{}, 3)
	done := make(chan error, 1)
	go func() {
		c := &Client{}
		_, err := c.withKeyRetries(ctx, Profile{RateLimitRetries: 2, RetryDelaySeconds: 60}, func(string) error {
			started <- struct{}{}
			return rateLimited
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
	}
	select {
	case <-done:
		t.Fatal("did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(started) != 0 {
			t.Fatal("repeated after cancel", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked on retry wait")
	}
}

func TestRateLimitRetriesNativeProtocols(t *testing.T) {
	for _, protocol := range []string{"anthropic", "gemini", "openai"} {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			var first atomic.Value
			c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
				checkHeaders(t, r, protocol)
				raw, _ := io.ReadAll(r.Body)
				if n.Add(1) == 1 {
					first.Store(string(raw))
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(429)
					return
				}
				if first.Load() != string(raw) {
					t.Error("request changed on retry")
				}
				const content = `{"advice":"safe result"}`
				switch protocol {
				case "openai":
					io.WriteString(w, goalBody(content))
				case "anthropic":
					fmt.Fprintf(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":%q}],"usage":{"input_tokens":20,"output_tokens":4}}`, content)
				case "gemini":
					fmt.Fprintf(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%q}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":4}}`, content)
				}
			})
			c.Protocol = protocol
			c.Options = Profile{RateLimitRetries: 2, RetryDelaySeconds: 1}
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
			if err != nil || p.Advice != "safe result" || p.Usage.RateLimitRetries != 1 || p.Usage.Input <= 0 || p.Usage.Estimated || n.Load() != 2 {
				t.Fatal("native retry", err, p.Usage, n.Load())
			}
		})
	}
}

func TestRateLimitRetriesUncertainResult(t *testing.T) {
	var calls atomic.Int64
	c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			w.WriteHeader(429)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	c.Options = Profile{RateLimitRetries: 2, RetryDelaySeconds: 1}
	p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
	unknownPost(t, err, errTransport)
	if p.Usage.RateLimitRetries != 1 || calls.Load() != 2 || p.Advice != "" {
		t.Fatal("replayed after lost response")
	}
}
