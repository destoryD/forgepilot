package agent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestInvalidReviewVerdictKeepsUsage(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "gemini", ProtocolAgentSDK} {
		t.Run(protocol, func(t *testing.T) {
			var output string
			var calls int
			mock := transport{func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch protocol {
				case "openai":
					fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":20,"completion_tokens":8}}`, output)
				case "anthropic":
					fmt.Fprintf(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":%q}],"usage":{"input_tokens":20,"output_tokens":8}}`, output)
				case "gemini":
					fmt.Fprintf(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%q}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":8}}`, output)
				case ProtocolAgentSDK:
					io.WriteString(w, sdkTestCompletion(output))
				}
			}}
			c := Client{Protocol: protocol, BaseURL: "https://model.invalid", Model: "reviewer", APIKey: fixtureKey, HTTPClient: &http.Client{Transport: mock}}
			want := Usage{Input: 20, Output: 8}
			if protocol == ProtocolAgentSDK {
				want.CacheRead, want.CacheWrite = 4, 3
			}
			for i, raw := range []string{
				`{}`, `{"feedback":"unconfirmed"}`, `{"approved":null,"feedback":"unconfirmed"}`,
				`{"approved":false}`, `{"approved":false,"feedback":"  "}`,
				`{"approved":true,"feedback":"bad\u0000text"}`,
				`{"approved":true,"feedback":"` + strings.Repeat("x", 4097) + `"}`,
				`{"approved":"true"}`,
			} {
				output = raw
				review, err := c.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
				if calls != i+1 || review != (Review{Usage: want}) || IsTransient(err) ||
					!errors.Is(err, ErrInvalidReview) && !(protocol == ProtocolAgentSDK && UncertainResult(err)) {
					t.Fatal("invalid review lost usage or supplied a verdict", i, calls, review, err)
				}
			}
		})
	}
}
