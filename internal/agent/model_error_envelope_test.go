package agent

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"forgepilot/internal/testhttp"
)

func TestModelErrorEnvelopeFields(t *testing.T) {
	for _, tc := range []struct {
		wire string
		ok   bool
	}{
		{`{"error":null,"errors":[],"success":true,"object":"chat.completion","type":"message"}`, true},
		{`{"errors":null,"choices":[{"error":null,"message":{"error":null}}]}`, true},
		{`{"metadata":{"error":"not a result"},"choices":[{"message":{"content":"error","metadata":{"success":false}}}]}`, true},
		{`{"error":null,"Error":null}`, false},
		{`{"eRR\u006fr":{}}`, false},
		{`{"error":"failed"}`, false},
		{`{"error":false}`, false},
		{`{"errors":[{"code":429}]}`, false},
		{`{"success":false}`, false},
		{`{"type":" ERROR "}`, false},
		{`{"object":"Error"}`, false},
		{`{"choices":[{"error":{"message":"late error"}}]}`, false},
		{`{"choices":[{"message":{"error":{"code":500}}}]}`, false},
		{`{"candidates":[{"errors":["blocked"]}]}`, false},
	} {
		for _, kind := range []modelDocument{chatEnvelope, goalEnvelope} {
			if modelJSON([]byte(tc.wire), kind) != tc.ok {
				t.Errorf("kind=%d, rejected=%v, document=%s", kind, tc.ok, tc.wire)
			}
		}
	}
}

// A successful HTTP status can carry an error alongside a complete-looking
// answer. Preserve reported counters but never use that answer or replay it.
func TestModelErrorEnvelopeProtocols(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "gemini"} {
		for _, stage := range []struct{ name, content string }{
			{"plan", `{"advice":"check x"}`},
			{"code", `{"summary":"fix","edits":[{"path":"a.go","before":"x","after":"y"}]}`},
			{"review", `{"approved":true,"feedback":"OK"}`},
			{"goal", goalReply},
		} {
			for _, tc := range []struct {
				name, field string
				accept      bool
			}{
				{"error", `"error":{"code":429,"message":"private-provider-failure"}`, false},
				{"null", `"error":null`, true},
			} {
				t.Run(protocol+"/"+stage.name+"/"+tc.name, func(t *testing.T) {
					want := Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}
					wire := goalBody(stage.content)
					switch protocol {
					case "anthropic":
						wire = fmt.Sprintf(`{"stop_reason":"end_turn","content":[{"type":"text","text":%q}],"usage":{"input_tokens":80,"cache_read_input_tokens":5,"cache_creation_input_tokens":7,"output_tokens":12}}`, stage.content)
					case "gemini":
						wire = fmt.Sprintf(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%q}]}}],"usageMetadata":{"promptTokenCount":92,"cachedContentTokenCount":5,"candidatesTokenCount":10,"thoughtsTokenCount":2}}`, stage.content)
						want.CacheWrite = 0
					}
					wire = strings.TrimSuffix(wire, "}") + "," + tc.field + "}"
					pool, err := NewKeyPool(fixtureKey, []string{testSecondary})
					if err != nil {
						t.Fatal(err)
					}
					var calls atomic.Int32
					s := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						checkHeaders(t, r, protocol)
						if n, err := io.Copy(io.Discard, r.Body); err != nil || n == 0 || r.Method != http.MethodPost {
							t.Error("missing generation request")
						}
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, wire)
					})
					c := Client{Protocol: protocol, BaseURL: s.URL, Model: "primary", ReviewModel: "critic", APIKey: fixtureKey, KeyPool: pool,
						Options: Profile{RateLimitRetries: 2, Fallback: &Fallback{Model: "standby"}}, HTTPClient: s.Client}
					task := Task{Files: map[string]string{"a.go": "x"}}
					var usage Usage
					var accepted, empty bool
					switch stage.name {
					case "plan":
						var plan Plan
						plan, err = c.Plan(t.Context(), task)
						usage, accepted, empty = plan.Usage, plan.Advice == "check x", plan.Advice == ""
					case "code":
						var patch Proposal
						patch, err = c.Propose(t.Context(), task)
						usage = patch.Usage
						accepted = patch.Changes["a.go"] == "y" && patch.Summary == "fix"
						empty = len(patch.Changes) == 0 && patch.Summary == ""
					case "review":
						var review Review
						review, err = c.Review(t.Context(), task, Proposal{Changes: map[string]string{"a.go": "y"}})
						usage = review.Usage
						accepted = review.Approved && review.Feedback == "OK"
						empty = !review.Approved && review.Feedback == ""
					case "goal":
						var draft GoalDraft
						draft, err = c.Decompose(t.Context(), GoalBrief{Title: "fix x"})
						usage, accepted, empty = draft.Usage, len(draft.Steps) == 2, len(draft.Steps) == 0
						if draft.Estimated {
							t.Error("ignored reported usage")
						}
					}
					if calls.Load() != 1 || pool.Health().Switches != 0 || usage != want {
						t.Fatalf("requests=%d switches=%d usage=%+v", calls.Load(), pool.Health().Switches, usage)
					}
					if tc.accept {
						if err != nil || !accepted {
							t.Fatal("error:null rejected", err)
						}
						return
					}
					if err == nil || !empty || IsTransient(err) || IsAuthError(err) || stage.name != "goal" && !UncertainResult(err) {
						t.Fatal("accepted or retryable provider failure", err)
					}
					if strings.Contains(err.Error(), "private-provider-failure") || strings.Contains(err.Error(), fixtureKey) {
						t.Fatal("private error message exposed")
					}
				})
			}
		}
	}
}
