package agent

import (
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestConflictingModelCounters(t *testing.T) {
	const open = `{"choices":[{"message":{"content":"{\"approved\":true}"}}],"usage":`
	const messages = `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"approved\":true}"}],"usage":`
	const gem = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"approved\":true}"}]}}],"usageMetadata":`
	const reserve = 16*1024 + 2656
	for _, tc := range []struct {
		name, protocol, wire string
		want                 Usage
	}{
		{"input high first", "openai", open + `{"prompt_tokens":150000,"PROMPT_TOKENS":1,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":1}}}`, Usage{Input: 150000, Output: 4, Estimated: true}},
		{"input high last", "openai", open + `{"prompt_tokens":1,"pr\u006fmpt_tokens":150000,"completion_tokens":4}}`, Usage{Input: 150000, Output: 4, Estimated: true}},
		{"output small", "openai", open + `{"prompt_tokens":7,"completion_tokens":6,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":2}}}`, Usage{Input: 7, Output: 700, CacheRead: 2, Estimated: true}},
		{"split usage objects", "openai", open + `{"prompt_tokens":7,"completion_tokens":9200},"USAGE":{"completion_tokens":4}}`, Usage{Input: 7, Output: 9200, Estimated: true}},
		{"null and missing", "openai", open + `{"prompt_tokens":null,"prompt_tokens":5}}`, Usage{Input: reserve, Estimated: true}},
		{"missing and null", "openai", open + `{"completion_tokens":4100,"completion_tokens":null}}`, Usage{Output: 4100, Estimated: true}},
		{"both repeated", "openai", open + `{"prompt_tokens":10,"completion_tokens":1100},"usage":{"prompt_tokens":2,"completion_tokens":4}}`, Usage{Input: reserve, Output: 1100, Estimated: true}},
		{"bad count before valid", "openai", open + `{"completion_tokens":"invalid","completion_tokens":12,"prompt_tokens":99}}`, Usage{Input: 99, Output: 700, Estimated: true}},
		{"messages input and cache", "anthropic", messages + `{"input_tokens":88000,"input_tokens":7,"cache_creation_input_tokens":3,"cache_read_input_tokens":200,"output_tokens":6}}`, Usage{Input: 88203, Output: 6, Estimated: true}},
		{"messages cache contributes to total", "anthropic", messages + `{"input_tokens":17,"cache_read_input_tokens":91000,"cache_read_input_tokens":3,"output_tokens":6}}`, Usage{Input: 91017, Output: 6, Estimated: true}},
		{"messages output", "anthropic", messages + `{"input_tokens":17,"cache_read_input_tokens":3,"output_tokens":90},"usage":{"output_tokens":1}}`, Usage{Input: 20, CacheRead: 3, Output: 700, Estimated: true}},
		{"gemini prompt", "gemini", gem + `{"promptTokenCount":18,"promptTokenCount":1,"candidatesTokenCount":4,"thoughtsTokenCount":2}}`, Usage{Input: reserve, Output: 6, Estimated: true}},
		{"gemini candidates", "gemini", gem + `{"promptTokenCount":18,"cachedContentTokenCount":7,"candidatesTokenCount":4200,"thoughtsTokenCount":2},"usageMetadata":{"candidatesTokenCount":1}}`, Usage{Input: 18, CacheRead: 7, Output: 4202, Estimated: true}},
		{"gemini thoughts", "gemini", gem + `{"promptTokenCount":18,"candidatesTokenCount":4,"thoughtsTokenCount":` + strconv.Itoa(math.MaxInt) + `,"thoughtsTokenCount":1}}`, Usage{Input: 18, Output: math.MaxInt, Estimated: true}},
		{"no repeats", "openai", open + `{"prompt_tokens":7,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":2}}}`, Usage{Input: 7, Output: 10, CacheRead: 2}},
		{"normal messages", "anthropic", messages + `{"input_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":2,"output_tokens":10}}`, Usage{Input: 7, Output: 10, CacheRead: 2, CacheWrite: 2}},
		{"normal gemini", "gemini", gem + `{"promptTokenCount":7,"cachedContentTokenCount":2,"candidatesTokenCount":8,"thoughtsTokenCount":2}}`, Usage{Input: 7, Output: 10, CacheRead: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) { calls++; return poolReply(200, tc.wire) })
			c.Protocol = tc.protocol
			c.Options = Profile{ContextKiB: 16, MaxTokens: 700, RateLimitRetries: 2}
			got, err := c.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
			if calls != 1 || got.Usage != tc.want || got.Approved == tc.want.Estimated || got.Feedback != "" || (err != nil) != tc.want.Estimated || IsTransient(err) || UncertainResult(err) != tc.want.Estimated {
				t.Fatalf("calls=%d approved=%v err=%v usage=%+v want=%+v", calls, got.Approved, err, got.Usage, tc.want)
			}
		})
	}
}

func TestConflictingGoalCounters(t *testing.T) {
	calls := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return poolReply(200, `{"choices":[{"message":{"content":"private-text"}}],"usage":{"prompt_tokens":23000,"prompt_tokens":2,"completion_tokens":7}}`)
	})
	got, err := c.Decompose(t.Context(), GoalBrief{Title: "goal"})
	if !UncertainResult(err) || calls != 1 || !got.Estimated || got.Usage != (Usage{Input: 23000, Output: 7}) || len(got.Steps) != 0 || strings.Contains(err.Error(), "private-text") {
		t.Fatalf("calls=%d err=%v estimate=%t usage=%+v", calls, err, got.Estimated, got.Usage)
	}
}

func TestConflictingCountersAfterReadFailure(t *testing.T) {
	const wire = `{"choices":[{"message":{"content":"private-text"}}],"usage":{"prompt_tokens":8,"completion_tokens":4100},"usage":{"completion_tokens":2}}`
	c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(wire)+32))
		io.WriteString(w, wire)
	})
	got, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
	if !UncertainResult(err) || got.Advice != "" || got.Usage != (Usage{Input: 8, Output: 4100, Estimated: true}) {
		t.Fatalf("err=%v usage=%+v", err, got.Usage)
	}
}
