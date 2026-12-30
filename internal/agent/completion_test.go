package agent

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAmbiguousCompletion(t *testing.T) {
	const approved = `"{\"approved\":true}"`
	const counts = `,"usage":{"prompt_tokens":5,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":2}}}`
	for _, tc := range []struct{ name, protocol, wire string }{
		{"truncation", "openai", `{"choices":[{"finish_reason":"length","finish_reason":"stop","message":{"content":` + approved + `}}]` + counts},
		{"refusal", "openai", `{"choices":[{"message":{"refusal":"private-text","Refusal":"","content":` + approved + `}}]` + counts},
		{"replaced choices", "openai", `{"choices":[{"finish_reason":"length"}],"ch\u006fices":[{"finish_reason":"stop","message":{"content":` + approved + `}}]` + counts},
		{"tool", "openai", `{"choices":[{"message":{"tool_calls":[{}],"tool\u005fcalls":[],"content":` + approved + `}}]` + counts},
		{"stop reason", "anthropic", `{"stop_reason":"max_tokens","STOP_REASON":"end_turn","content":[{"type":"text","text":` + approved + `}],"usage":{"input_tokens":3,"cache_read_input_tokens":2,"output_tokens":4}}`},
		{"safety", "gemini", `{"candidates":[{"finishReason":"SAFETY","finish\u0052eason":"STOP","content":{"parts":[{"text":` + approved + `}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4,"cachedContentTokenCount":2}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			mock := transport{func(w http.ResponseWriter, r *http.Request) {
				calls++
				io.WriteString(w, tc.wire)
			}}
			c := Client{Protocol: tc.protocol, BaseURL: "https://test.invalid", Model: "model", APIKey: fixtureKey, HTTPClient: &http.Client{Transport: mock}, Options: Profile{RateLimitRetries: 2}}
			review, err := c.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
			if !errors.Is(err, errIncomplete) || IsTransient(err) || IsAuthError(err) || !UncertainResult(err) || strings.Contains(err.Error(), "private-text") || review.Approved || review.Feedback != "" || calls != 1 || review.Usage != (Usage{Input: 5, Output: 4, CacheRead: 2}) {
				t.Fatalf("approved=%v usage=%+v calls=%d error=%v", review.Approved, review.Usage, calls, err)
			}
		})
	}
}

func TestAmbiguousCompletionPartialUsage(t *testing.T) {
	calls := 0
	mock := transport{func(w http.ResponseWriter, r *http.Request) {
		calls++
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","finish_reason":"length","message":{"content":"{\"advice\":\"unused\"}"}}],"usage":{"prompt_tokens":150000}}`)
	}}
	c := Client{BaseURL: "https://test.invalid", Model: "model", APIKey: fixtureKey, HTTPClient: &http.Client{Transport: mock}}
	p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a.go": "x"}})
	if !UncertainResult(err) || IsTransient(err) || p.Advice != "" || calls != 1 || p.Usage != (Usage{Input: 150000}) {
		t.Fatalf("partial counters must survive without invented usage: usage=%+v calls=%d error=%v", p.Usage, calls, err)
	}
}

func TestCompletionWithAmbiguousCacheDetail(t *testing.T) {
	mock := transport{func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"approved\":true}"}}],"usage":{"prompt_tokens":5,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":1,"cached_tokens":2}}}`)
	}}
	c := Client{BaseURL: "https://test.invalid", Model: "model", APIKey: fixtureKey, HTTPClient: &http.Client{Transport: mock}}
	review, err := c.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
	if err != nil || !review.Approved || review.Usage != (Usage{Input: 5, Output: 4}) {
		t.Fatalf("approved=%v usage=%+v error=%v", review.Approved, review.Usage, err)
	}
}
