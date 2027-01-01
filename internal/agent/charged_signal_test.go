package agent

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestChargedSignalStopsReview(t *testing.T) {
	// Totals and subsets indicate possible billing without establishing
	// either billable dimension. Even a valid verdict must be ignored.
	for _, tc := range []struct {
		name, protocol string
		status         int
		counters       string
	}{
		{"total", "openai", 429, `"total_tokens":37`},
		{"compatible", "", 503, `"total_tokens":37`},
		{"read", "openai", 401, `"prompt_tokens_details":{"cached_tokens":4}`},
		{"write", "openai", 403, `"prompt_tokens_details":{"cache_write_tokens":3}`},
		{"reasoning", "openai", 429, `"completion_tokens_details":{"reasoning_tokens":11}`},
		{"hit", "openai", 429, `"prompt_cache_hit_tokens":7`},
		{"miss", "openai", 408, `"prompt_cache_miss_tokens":9`},
		{"gemini total", "gemini", 429, `"totalTokenCount":37`},
		{"gemini cache", "gemini", 503, `"cachedContentTokenCount":8`},
		{"gemini tools", "gemini", 429, `"toolUsePromptTokenCount":2`},
		{"duplicate total", "openai", 429, `"total_tokens":37,"total_tokens":0`},
		{"short writes", "anthropic", 503, `"cache_creation":{"ephemeral_5m_input_tokens":9}`},
		{"long writes", "anthropic", 429, `"cache_creation":{"ephemeral_1h_input_tokens":4}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"usage":{` + tc.counters + `},"choices":[{"message":{"content":"{\"approved\":true,\"feedback\":\"private-reply\"}"}}]}`
			next := goalBody(`{"approved":true,"feedback":"second dispatch"}`)
			if tc.protocol == "gemini" {
				body = `{"usageMetadata":{` + tc.counters + `},"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"approved\":true,\"feedback\":\"private-reply\"}"}]}}]}`
				next = `{"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":2},"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"approved\":true}"}]}}]}`
			}
			if tc.protocol == "anthropic" {
				body = `{"usage":{` + tc.counters + `},"stop_reason":"end_turn","content":[{"type":"text","text":"{\"approved\":true}"}]}`
				next = `{"usage":{"input_tokens":3,"output_tokens":6},"stop_reason":"end_turn","content":[{"type":"text","text":"{\"approved\":true}"}]}`
			}
			calls := 0
			c := pooledClient(t, func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return poolReply(tc.status, body)
				}
				return poolReply(200, next)
			})
			c.Protocol = tc.protocol
			c.Options = Profile{RateLimitRetries: 2, Fallback: &Fallback{Model: "other"}}
			before := c.KeyPool.Health()
			r, err := c.Review(t.Context(), Task{Files: map[string]string{"a": "x"}}, Proposal{Changes: map[string]string{"a": "y"}})
			// IsTransient authorizes the engine to invoke the fallback model.
			if calls != 1 || c.KeyPool.Health() != before || r != (Review{}) || !UncertainResult(err) ||
				IsTransient(err) || IsAuthError(err) || errors.Is(err, statusError(tc.status)) || strings.Contains(err.Error(), "private") {
				t.Fatalf("calls=%d pool=%+v approved=%v usage=%+v err=%v", calls, c.KeyPool.Health(), r.Approved, r.Usage, err)
			}
		})
	}
}

func TestChargedSignalAfterKeySwitch(t *testing.T) {
	// The first 429 permits a key switch. The last key must not enter
	// the separate same-key retry loop after reporting potential charges.
	calls := 0
	c := pooledClient(t, func(*http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return poolReply(429, "")
		case 2:
			return poolReply(429, `{"usage":{"total_tokens":37}}`)
		default:
			return poolReply(200, goalBody(`{"advice":"unexpected retry"}`))
		}
	})
	c.Options = Profile{RateLimitRetries: 1, RetryDelaySeconds: 1}
	p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
	h := c.KeyPool.Health()
	if calls != 2 || h.Limited != 1 || h.LastLimited != 1 || h.Switches != 1 || p.Advice != "" || p.Usage != (Usage{}) || !UncertainResult(err) {
		t.Fatal("unexpected retry after metered rejection", calls, h, p.Usage, err)
	}
}

func TestChargedSignalScope(t *testing.T) {
	for _, tc := range []struct{ name, protocol, body string }{
		{"empty", "openai", `{"usage":{}}`},
		{"zero", "openai", `{"usage":{"total_tokens":0,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"completion_tokens_details":{"reasoning_tokens":0},"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":0}}`},
		{"nested", "openai", `{"error":{"usage":{"total_tokens":9,"prompt_cache_hit_tokens":7}}}`},
		{"foreign", "openai", `{"usageMetadata":{"totalTokenCount":9}}`},
		{"anthropic", "anthropic", `{"usage":{"total_tokens":9,"prompt_cache_miss_tokens":7}}`},
		{"gemini zero", "gemini", `{"usageMetadata":{"totalTokenCount":0,"cachedContentTokenCount":0,"toolUsePromptTokenCount":0}}`},
		{"gemini nested", "gemini", `{"error":{"usageMetadata":{"totalTokenCount":9}}}`},
		{"gemini foreign", "gemini", `{"usage":{"total_tokens":9}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := pooledClient(t, func(*http.Request) (*http.Response, error) {
				calls++
				return poolReply(429, tc.body)
			})
			c.Protocol = tc.protocol
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
			h := c.KeyPool.Health()
			if calls != 2 || h.Limited != 2 || h.Switches != 1 || !IsTransient(err) || !errors.Is(err, statusError(429)) || p.Usage != (Usage{}) {
				t.Fatalf("unexpected rejection calls=%d pool=%+v usage=%+v err=%v", calls, h, p.Usage, err)
			}
		})
	}
}

func TestChargedSignalGoalAndCatalog(t *testing.T) {
	const body = `{"usage":{"total_tokens":37},"error":{"message":"private-diagnostics"}}`
	calls := 0
	c := pooledClient(t, func(*http.Request) (*http.Response, error) {
		calls++
		return poolReply(503, body)
	})
	g, err := c.Decompose(t.Context(), GoalBrief{Title: "inspect"})
	if calls != 1 || len(g.Steps) != 0 || g.Usage != (Usage{}) || !UncertainResult(err) || IsTransient(err) || strings.Contains(err.Error(), "private") {
		t.Error("unexpected goal disposition", calls, g.Usage, err)
	}
	if _, err := c.Catalog(t.Context()); calls != 2 || !IsTransient(err) || !errors.Is(err, statusError(503)) || UncertainResult(err) {
		t.Fatal("catalog GET treated as generation", calls, err)
	}
}
