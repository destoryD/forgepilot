package agent

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

func TestIncompleteRejectionStopsGeneration(t *testing.T) {
	const billed = `{"usage":{"prompt_tokens":100,"completion_tokens":10}}`
	atLimit := billed + strings.Repeat(" ", maxResponse-len(billed))
	for _, tc := range []struct {
		name, protocol string
		status         int
		payload        string
		readFailure    bool
		want           Usage
		cause          error
	}{
		// A prefix that happens to parse must not be trusted once the body
		// exceeds the limit, even when it contains counters.
		{"oversized valid prefix", "openai", 429, atLimit + " trailing data", false, Usage{}, errTooLarge},
		{"oversized empty error", "anthropic", 403, strings.Repeat(" ", maxResponse+1), false, Usage{}, errTooLarge},
		{"truncated credentials error", "openai", 401, `{"usage":{"prompt_tokens":90},"error":`, true, Usage{}, errTransport},
		{"empty rate limit", "gemini", 429, "", true, Usage{}, errTransport},
		{"interrupted server error", "anthropic", 503, `{"error":"private diagnostics"}`, true, Usage{}, errTransport},
		{"metered at limit", "openai", 429, atLimit, true, Usage{Input: 100, Output: 10}, errTransport},
		{"sdk interrupted rejection", ProtocolAgentSDK, 429, `{"status":"rejected"}`, true, Usage{}, errIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return poolReply(200, goalBody(`{"advice":"unexpected retry"}`))
				}
				if !tc.readFailure {
					return poolReply(tc.status, tc.payload)
				}
				body := io.MultiReader(strings.NewReader(tc.payload), iotest.ErrReader(errors.New("private diagnostics")))
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(body)}, nil
			})
			c.Protocol = tc.protocol
			c.Options = Profile{RateLimitRetries: 2}
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
			if calls != 1 || p.Advice != "" || p.Usage != tc.want || errors.Is(err, statusError(tc.status)) {
				t.Fatalf("calls=%d usage=%+v err=%v", calls, p.Usage, err)
			}
			unknownPost(t, err, tc.cause)
			if h := c.KeyPool.Health(); h.Limited+h.Switches+h.Rejected != 0 || h.Preferred != 1 {
				t.Fatal("uncertain result changed key preferences", h)
			}
		})
	}
}

func TestIncompleteRejectionGoal(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		want          Usage
	}{
		{"truncated", `{"usage":{"prompt_tokens":92},`, Usage{}},
		{"no counters before EOF", `{"error":"busy"}`, Usage{}},
		{"complete before EOF", goalBody(goalReply), Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Length", strconv.Itoa(len(tc.payload)+10))
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, tc.payload)
			})
			g, err := c.Decompose(t.Context(), GoalBrief{Title: "inspect", Description: "verify migration"})
			unknownPost(t, err, errTransport)
			if len(g.Steps) != 0 || g.Estimated || g.Usage != tc.want {
				t.Fatal("accepted untrusted plan or lost usage", g.Usage)
			}
		})
	}
}

func TestIncompleteRejectionScope(t *testing.T) {
	calls := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return &http.Response{StatusCode: 503, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}, nil
		}
		calls++
		if calls == 1 {
			return poolReply(429, "{}"+strings.Repeat(" ", maxResponse-2))
		}
		return poolReply(200, goalBody(`{"advice":"ok"}`))
	})
	if _, err := c.Catalog(t.Context()); !IsTransient(err) || !errors.Is(err, statusError(503)) || UncertainResult(err) {
		t.Fatal("changed GET status handling", err)
	}
	p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
	if err != nil || calls != 2 || p.Advice != "ok" || c.KeyPool.Health().Limited != 1 {
		t.Fatal("complete unmetered rejection at limit did not rotate", calls, err)
	}
}
