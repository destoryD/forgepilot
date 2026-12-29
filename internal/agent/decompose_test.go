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
	"testing"
	"time"
)

const goalReply = `{"steps":[{"title":"补充测试","description":"确认边界","priority":true,"milestone":"阶段一","depends_on":[2]},{"title":"确认需求","depends_on":[]}]}`

func goalBody(content string) string {
	s, _ := json.Marshal(content)
	return fmt.Sprintf(`{"usage":{"prompt_tokens":92,"completion_tokens":12,"prompt_tokens_details":{"cached_tokens":5,"cache_write_tokens":7}},"choices":[{"message":{"content":%s},"finish_reason":"stop"}]}`, s)
}

func TestDecomposeProtocols(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "gemini"} {
		t.Run(protocol, func(t *testing.T) {
			brief := GoalBrief{Title: "改善结算", Description: "添加测试\n关注边界"}
			calls := 0
			client := &Client{Protocol: protocol, BaseURL: "https://unused.invalid/v1", Model: "planner", ReviewModel: "different-review", APIKey: fixtureKey,
				Options: Profile{Prompt: "operator-private-directive", ContextKiB: 256, MaxTokens: 65536, Timeout: 600, Fallback: &Fallback{Model: "different-fallback"}}}
			client.HTTPClient = &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				checkHeaders(t, r, protocol)
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > GoalTimeoutSeconds*time.Second || r.Method != "POST" || r.URL.RawQuery != "" {
					t.Fatal("wrong method or deadline")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range []string{"operator-private-directive", fixtureKey, "different-review", "different-fallback", `"tools"`, `"functions"`, `"file_excerpts"`, `"allowed_paths"`} {
					if strings.Contains(string(raw), s) {
						t.Fatal("unexpected private data, context, tools or fallback in prompt")
					}
				}
				var in struct {
					Model, System     string
					Messages          []struct{ Role, Content string }
					Max               int `json:"max_tokens"`
					SystemInstruction struct{ Parts []struct{ Text string } }
					Contents          []struct {
						Role  string
						Parts []struct{ Text string }
					}
					GenerationConfig struct{ MaxOutputTokens int }
				}
				if json.Unmarshal(raw, &in) != nil {
					t.Fatal("malformed request")
				}
				answer, _ := json.Marshal(goalReply)
				var system, user, response string
				switch protocol {
				case "openai":
					if r.URL.Path != "/v1/chat/completions" || len(in.Messages) != 2 || in.Messages[0].Role != "system" || in.Messages[1].Role != "user" || in.Model != "planner" || in.Max != GoalMaxTokens {
						t.Fatal("wrong Chat request")
					}
					system, user = in.Messages[0].Content, in.Messages[1].Content
					response = goalBody(goalReply)
				case "anthropic":
					if r.URL.Path != "/v1/messages" || len(in.Messages) != 1 || in.Messages[0].Role != "user" || in.Model != "planner" || in.Max != GoalMaxTokens {
						t.Fatal("wrong Messages request")
					}
					system, user = in.System, in.Messages[0].Content
					response = fmt.Sprintf(`{"stop_reason":"end_turn","content":[{"type":"text","text":%s}],"usage":{"input_tokens":80,"cache_read_input_tokens":5,"cache_creation_input_tokens":7,"output_tokens":12}}`, answer)
				case "gemini":
					if r.URL.Path != "/v1/models/planner:generateContent" || in.GenerationConfig.MaxOutputTokens != GoalMaxTokens || len(in.SystemInstruction.Parts) != 1 || len(in.Contents) != 1 || in.Contents[0].Role != "user" || len(in.Contents[0].Parts) != 1 {
						t.Fatal("wrong generateContent request")
					}
					system, user = in.SystemInstruction.Parts[0].Text, in.Contents[0].Parts[0].Text
					response = fmt.Sprintf(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%s}]}}],"usageMetadata":{"promptTokenCount":92,"cachedContentTokenCount":5,"candidatesTokenCount":10,"thoughtsTokenCount":2}}`, answer)
				}
				expected, _ := json.Marshal(brief)
				if system != goalPrompt || user != string(expected) || len(user)+len(system) > GoalContextKiB*1024 {
					t.Fatal("payload leaked additional data")
				}
				return poolReply(200, response)
			})}
			v, err := client.Decompose(t.Context(), brief)
			want := Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}
			if protocol == "gemini" {
				want.CacheWrite = 0
			}
			if err != nil || calls != 1 || v.Estimated || v.Usage != want || len(v.Steps) != 2 || v.Steps[0].Title != "补充测试" || !v.Steps[0].Priority || v.Steps[0].Milestone != "阶段一" || !slices.Equal(v.Steps[0].DependsOn, []int{2}) {
				t.Fatal("bad draft", err)
			}
			body, _ := json.Marshal(v)
			if strings.Contains(string(body), "usage") || strings.Contains(string(body), "Usage") || strings.Contains(string(body), "Estimated") || !strings.Contains(string(body), `"steps"`) {
				t.Fatal("bad draft JSON shape")
			}
		})
	}
}

func TestDecomposeStrictStepsAndUsage(t *testing.T) {
	var content string
	calls := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return poolReply(200, goalBody(content))
	})
	brief := GoalBrief{Title: "goal"}
	oversized := func(label string, n int) string {
		return fmt.Sprintf(`{"steps":[{"title":"a",%q:%q}]}`, label, strings.Repeat("长", n))
	}
	rows := make([]GoalStep, 25)
	for i := range rows {
		rows[i].Title = fmt.Sprintf("step %d", i)
	}
	many, _ := json.Marshal(GoalDraft{Steps: rows})
	cases := []string{
		"DO_NOT_LEAK", "", `null`, `[]`, `{}`, goalReply + "{}", goalReply + " trailing",
		`{"steps":null}`, `{"steps":[]}`, `{"steps":[null]}`, `{"steps":[{}]}`, `{"steps":[{"title":"  "}]}`,
		`{"steps":[{"Title":"a"}]}`, `{"ſteps":[{"title":"a"}]}`, `{"steps":[{"title":"a","ti\u0074le":"b"}]}`,
		`{"steps":[],"steps":[{"title":"a"}]}`, `{"steps":[{"title":"a","priority":null}]}`, `{"steps":[{"title":"a","description":null}]}`,
		`{"steps":[{"title":"a","depends_on":null}]}`, `{"steps":[{"title":"a","depends_on":["1"]}]}`, `{"steps":[{"title":"a","depends_on":[1.0]}]}`,
		`{"steps":[{"title":"a","depends_on":[1]}]}`, `{"steps":[{"title":"a","depends_on":[0]},{"title":"b"}]}`,
		`{"steps":[{"title":"a","depends_on":[3]},{"title":"b"}]}`, `{"steps":[{"title":"a","depends_on":[2,2]},{"title":"b"},{"title":"c"}]}`,
		`{"steps":[{"title":"a","depends_on":[2]},{"title":"b","depends_on":[1]}]}`,
		`{"steps":[{"title":"a"},{"title":" A "}]}`, `{"steps":[{"title":"a","repo":"DO_NOT_LEAK"}]}`,
		`{"steps":[{"title":"a","command":"DO_NOT_LEAK"}]}`, `{"steps":[{"title":"a"}],"approved":true}`,
		`{"steps":[{"title":"a","priority":"true"}]}`, `{"steps":[{"title":"a\nline"}]}`, `{"steps":[{"title":"a\u0000"}]}`,
		`{"steps":[{"title":"a\u202e"}]}`, `{"steps":[{"title":"a\ud800"}]}`,
		`{"steps":[{"title":"a","description":"Bearer synthetic-token"}]}`, `{"steps":[{"title":"a","milestone":"agent-private-\u0066irst"}]}`,
		`{"steps":[{"title":"agent-private-second"}]}`, `{"steps":[{"title":"a","description":"password=badsample"}]}`,
		`{"steps":[{"title":"` + strings.Repeat("汉", 141) + `"}]}`, oversized("description", 701), oversized("milestone", 41), string(many),
	}
	for i, bad := range cases {
		content = bad
		got, err := c.Decompose(t.Context(), brief)
		if err == nil || len(got.Steps) != 0 || got.Estimated || got.Usage != (Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}) || strings.Contains(err.Error(), "DO_NOT_LEAK") || strings.Contains(err.Error(), "agent-private") {
			t.Fatal("unsafe step or usage loss", i, err)
		}
	}
	if calls != len(cases) {
		t.Fatal("invalid result caused extra requests")
	}
	full, _ := json.Marshal(GoalDraft{Steps: rows[:24]})
	content = string(full)
	if v, err := c.Decompose(t.Context(), brief); err != nil || len(v.Steps) != 24 {
		t.Fatal("rejected 24 steps")
	}
}

func TestDecomposeNeverRetriesOrSwitchesKey(t *testing.T) {
	for _, code := range []int{302, 401, 403, 429, 500, 503, 0} {
		n := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			n++
			if r.Header.Get("Authorization") != "Bearer "+testPrimary {
				t.Fatal("unexpected alternate credential")
			}
			if code == 0 {
				return nil, errors.New("DO_NOT_LEAK")
			}
			v, _ := poolReply(code, "DO_NOT_LEAK")
			v.Header = http.Header{"Location": []string{"https://other.invalid/"}}
			return v, nil
		})
		c.Options.Fallback = &Fallback{Model: "other"}
		c.KeyPool.observe(1, nil, false)
		before := c.KeyPool.Health()
		got, err := c.Decompose(t.Context(), GoalBrief{Title: "goal"})
		if err == nil || n != 1 || got.Usage != (Usage{}) || len(got.Steps) != 0 || strings.Contains(err.Error(), "DO_NOT_LEAK") || c.KeyPool.Health() != before {
			t.Fatal("retried or disclosed failure", code, n, err)
		}
	}
}

func TestDecomposeUsageOnBadOrMissingResponses(t *testing.T) {
	for _, tc := range []struct {
		protocol, body string
		want           Usage
		estimated      bool
	}{
		{"openai", `{"usage":{"prompt_tokens":99999,"completion_tokens":9000},"choices":[{"finish_reason":"length","message":{"content":"DO_NOT_LEAK"}}]}`, Usage{Input: 99999, Output: 9000}, false},
		{"anthropic", `{"usage":{"input_tokens":8,"output_tokens":9},"content":[{"type":"tool_use"}]}`, Usage{Input: 8, Output: 9}, false},
		{"anthropic", `{"usage":{"input_tokens":8,"output_tokens":9},"content":[{"type":"text","text":123}]}`, Usage{Input: 8, Output: 9}, false},
		{"anthropic", `{"usage":{"cache_read_input_tokens":100,"output_tokens":9},"content":[]}`, Usage{Input: GoalContextKiB*1024 + 2656, Output: 9}, true},
		{"gemini", `{"usageMetadata":{"promptTokenCount":8,"thoughtsTokenCount":50},"candidates":[]}`, Usage{Input: 8, Output: 700}, true},
		{"gemini", `{"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":9},"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{}}]}}]}`, Usage{Input: 8, Output: 9}, false},
		{"gemini", `{"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":9},"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":false}]}}]}`, Usage{Input: 8, Output: 9}, false},
		{"openai", `{"usage":{"prompt_tokens":8},"choices":[{"message":{"content":"DO_NOT_LEAK"}}]}`, Usage{Input: 8, Output: 700}, true},
		{"openai", `{"usage":{"completion_tokens":10},"choices":[{"message":{"content":"DO_NOT_LEAK"}}]}`, Usage{Input: GoalContextKiB*1024 + 2656, Output: 10}, true},
		{"openai", `{"choices":[{"message":{"tool_calls":[{}],"content":"DO_NOT_LEAK"}}]}`, Usage{Input: GoalContextKiB*1024 + 2656, Output: 700}, true},
		{"openai", `{"choices":[],` + goalBody(goalReply)[1:], Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}, false},
	} {
		calls := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			calls++
			d, ok := r.Context().Deadline()
			if !ok || time.Until(d) > 5*time.Second {
				t.Fatal("profile timeout ceiling lost")
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "700") {
				t.Fatal("profile output ceiling lost")
			}
			return poolReply(200, tc.body)
		})
		c.Options.MaxTokens, c.Options.Timeout, c.Protocol = 700, 5, tc.protocol
		v, err := c.Decompose(t.Context(), GoalBrief{Title: "goal"})
		if err == nil || calls != 1 || v.Usage != tc.want || v.Estimated != tc.estimated || len(v.Steps) != 0 || strings.Contains(err.Error(), "DO_NOT_LEAK") {
			t.Fatal(tc.protocol, "lost usage or leaked invalid response", v.Usage, err)
		}
	}
}

func TestDecomposePreflight(t *testing.T) {
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		t.Fatal("made a request for invalid brief")
		return nil, nil
	})
	for _, p := range []GoalBrief{
		{}, {Title: "   "}, {Title: "bad\nline"}, {Title: strings.Repeat("a", 121)}, {Title: "test", Description: strings.Repeat("汉", 801)},
		{Title: "sensitive", Description: testPrimary}, {Title: "before " + testSecondary}, {Title: "key", Description: "-----BEGIN PRIVATE KEY-----"},
		{Title: "token=anything"}, {Title: "bad", Description: "https://a:b@example.invalid/"}, {Title: "bad", Description: "a\x00b"},
	} {
		if c.ValidateGoalBrief(p) == nil {
			t.Fatal("bad preflight accepted")
		}
		if d, err := c.Decompose(t.Context(), p); err == nil || d.Usage != (Usage{}) || len(d.Steps) > 0 {
			t.Fatal("preflight not enforced")
		}
	}
	ok := GoalBrief{Title: strings.Repeat("<", 120), Description: strings.Repeat(">", 800)}
	if c.ValidateGoalBrief(GoalBrief{Title: "task-decomposition requirements"}) != nil {
		t.Fatal("ordinary title mistaken for a key")
	}
	raw, _ := json.Marshal(ok)
	if c.ValidateGoalBrief(ok) != nil || len(raw)+len(goalPrompt) > GoalContextKiB*1024 {
		t.Fatal("valid brief exceeds planned ceiling")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Decompose(ctx, ok); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled request was sent")
	}
	c.Model = ""
	if _, err := c.Decompose(t.Context(), ok); err == nil {
		t.Fatal("accepted missing model")
	}
}
