package agent

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestChargedRejectionStopsAutomaticRequests(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		status         int
		payload        string
		want           Usage
	}{
		{"rate limit", "openai", 429, `{"error":{"message":"private diagnostics"},"usage":{"prompt_tokens":100,"completion_tokens":10}}`, Usage{Input: 100, Output: 10}},
		{"credential", "openai", 401, goalBody(`{"advice":"private-reply"}`), Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}},
		{"partial", "openai", 503, `{"usage":{"completion_tokens":8}}`, Usage{Output: 8}},
		{"messages", "anthropic", 403, `{"type":"error","usage":{"input_tokens":11,"output_tokens":2,"cache_read_input_tokens":7,"cache_creation_input_tokens":3}}`, Usage{Input: 21, Output: 2, CacheRead: 7, CacheWrite: 3}},
		{"thoughts", "gemini", 500, `{"error":{"code":500},"usageMetadata":{"promptTokenCount":34,"cachedContentTokenCount":5,"candidatesTokenCount":2,"thoughtsTokenCount":6}}`, Usage{Input: 34, Output: 8, CacheRead: 5}},
		{"conflicting", "openai", 408, `{"usage":{"prompt_tokens":29,"completion_tokens":10,"completion_tokens":2}}`, Usage{Input: 29, Output: 700, Estimated: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return poolReply(503, "unexpected retry")
				}
				return poolReply(tc.status, tc.payload)
			})
			c.Protocol = tc.protocol
			c.Options = Profile{MaxTokens: 700, RateLimitRetries: 2}
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
			if calls != 1 || p.Advice != "" || p.Usage != tc.want || !UncertainResult(err) || IsTransient(err) || IsAuthError(err) || errors.Is(err, statusError(tc.status)) {
				t.Fatalf("unexpected disposition calls=%d usage=%+v err=%v", calls, p.Usage, err)
			}
			if h := c.KeyPool.Health(); h.Limited+h.Switches+h.Rejected != 0 || h.Preferred != 1 || strings.Contains(err.Error(), "private") {
				t.Fatal("disclosed diagnostics or changed key preferences")
			}
		})
	}
}

func TestModelErrorEnvelopeChargedStatus(t *testing.T) {
	// Only the first explicit, unmetered rejection can select another key.
	// Keep counters when a later response ends with an unexpected EOF.
	const payload = `{"error":{"message":"private diagnostics"},"usage":{"prompt_tokens":17,"completion_tokens":6},"choices":[{"message":{"content":"{\"approved\":true}"}}]}`
	var calls atomic.Int32
	c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)+11))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, payload)
	})
	pool, err := NewKeyPool(fixtureKey, []string{testSecondary, "unused-spare"})
	if err != nil {
		t.Fatal(err)
	}
	c.KeyPool = pool
	c.Options = Profile{RateLimitRetries: 2}
	r, err := c.Review(t.Context(), Task{Files: map[string]string{"a": "x"}}, Proposal{Changes: map[string]string{"a": "y"}})
	if !UncertainResult(err) || r.Approved || r.Feedback != "" || r.Usage != (Usage{Input: 17, Output: 6}) || strings.Contains(err.Error(), "private") {
		t.Fatal("metered error accepted or usage lost", r.Usage, err)
	}
	if h := pool.Health(); calls.Load() != 2 || h.Switches != 1 || h.Limited != 1 || h.LastLimited != 1 {
		t.Fatal(calls.Load(), h)
	}
}

func TestChargedRejectionGoal(t *testing.T) {
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) { return poolReply(429, goalBody(goalReply)) })
	g, err := c.Decompose(t.Context(), GoalBrief{Title: "inspect", Description: "verify migration"})
	if !UncertainResult(err) || len(g.Steps) != 0 || g.Estimated || g.Usage != (Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}) {
		t.Fatal("lost usage or accepted a rejected plan", g.Usage, err)
	}
}

func TestChargedRejectionScope(t *testing.T) {
	for _, body := range []string{"", `{"usage":{"prompt_tokens":0,"completion_tokens":0}}`, `{"error":{"usage":{"prompt_tokens":17}}}`, `{"usage":{"input_tokens":120}}`} {
		calls := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return poolReply(429, body)
			}
			return poolReply(200, goalBody(`{"advice":"ok"}`))
		})
		p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
		if err != nil || calls != 2 || p.Advice != "ok" || c.KeyPool.Health().Limited != 1 {
			t.Fatal("plain rejection did not rotate", calls, err)
		}
	}
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) { return poolReply(503, goalBody(goalReply)) })
	if _, err := c.Catalog(t.Context()); !IsTransient(err) || !errors.Is(err, statusError(503)) || UncertainResult(err) {
		t.Fatal("changed catalog status handling", err)
	}
}
