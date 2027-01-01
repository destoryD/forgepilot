package agent

import (
	"net/http"
	"testing"
)

func TestPartialMeterComponents(t *testing.T) {
	const messages = `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"approved\":true}"}],"usage":`
	const gemini = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"approved\":true}"}]}}],"usageMetadata":`
	const reserve = 16*1024 + 2656
	for _, tc := range []struct {
		name, protocol, body string
		want                 Usage
	}{
		{"read only", "anthropic", messages + `{"cache_read_input_tokens":100,"output_tokens":7}}`, Usage{Input: reserve, CacheRead: 100, Output: 7, Estimated: true}},
		{"write only", "anthropic", messages + `{"cache_creation_input_tokens":16000,"output_tokens":7}}`, Usage{Input: reserve, CacheWrite: 16000, Output: 7, Estimated: true}},
		{"higher input", "anthropic", messages + `{"input_tokens":null,"cache_read_input_tokens":10,"cache_creation_input_tokens":50000,"output_tokens":7}}`, Usage{Input: 50010, CacheRead: 10, CacheWrite: 50000, Output: 7, Estimated: true}},
		{"zero uncached", "anthropic", messages + `{"input_tokens":0,"cache_creation_input_tokens":9,"output_tokens":7}}`, Usage{Input: 9, CacheWrite: 9, Output: 7}},
		{"thoughts only", "gemini", gemini + `{"promptTokenCount":20,"cachedContentTokenCount":4,"thoughtsTokenCount":6}}`, Usage{Input: 20, CacheRead: 4, Output: 700, Estimated: true}},
		{"higher output", "gemini", gemini + `{"promptTokenCount":20,"candidatesTokenCount":null,"thoughtsTokenCount":800}}`, Usage{Input: 20, Output: 800, Estimated: true}},
		{"zero candidates", "gemini", gemini + `{"promptTokenCount":20,"candidatesTokenCount":0,"thoughtsTokenCount":6}}`, Usage{Input: 20, Output: 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, status := range []int{200, 503} {
				calls := 0
				client := pooledClient(t, func(*http.Request) (*http.Response, error) {
					calls++
					return poolReply(status, tc.body)
				})
				client.Protocol = tc.protocol
				client.Options = Profile{ContextKiB: 16, MaxTokens: 700}
				r, err := client.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
				if calls != 1 || r.Usage != tc.want || r.Approved != (status == 200) ||
					(err == nil) != (status == 200) || UncertainResult(err) != (status == 503) || IsTransient(err) {
					t.Errorf("HTTP %d calls=%d review=%+v err=%v want usage=%+v", status, calls, r, err, tc.want)
				}
			}
		})
	}
}
