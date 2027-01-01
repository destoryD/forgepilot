package agent

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCacheUsageByProtocol(t *testing.T) {
	split := Usage{Input: 100, Output: 5, CacheRead: 40, CacheWrite: 20}
	read := Usage{Input: 100, Output: 5, CacheRead: 40}
	plain := Usage{Input: 100, Output: 5}
	for _, tc := range []struct {
		name, protocol, part string
		want                 Usage
	}{
		{"chat", "openai", `"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":20}`, split},
		{"deepseek", "openai", `"prompt_cache_hit_tokens":40,"prompt_cache_miss_tokens":60`, read},
		{"matching fields counted once", "openai", `"prompt_cache_hit_tokens":40,"prompt_tokens_details":{"cached_tokens":40}`, read},
		{"miss alone", "openai", `"prompt_cache_miss_tokens":60`, plain},
		{"conflicting aliases", "openai", `"prompt_cache_hit_tokens":50,"prompt_tokens_details":{"cached_tokens":40}`, plain},
		{"inconsistent misses", "openai", `"prompt_cache_hit_tokens":40,"prompt_cache_miss_tokens":70`, plain},
		{"undocumented", "openai", `"cache_read_tokens":40,"cache_write_tokens":20`, plain},
		{"malformed", "openai", `"prompt_tokens_details":{"cached_tokens":"40","cache_write_tokens":20}`, plain},
		{"invalid details", "openai", `"prompt_tokens_details":"unavailable"`, plain},
		{"negative", "openai", `"prompt_tokens_details":{"cached_tokens":-10}`, plain},
		{"overlap", "openai", `"prompt_tokens_details":{"cached_tokens":90,"cache_write_tokens":20}`, plain},
		{"repeated", "openai", `"prompt_tokens_details":{"cached_tokens":90,"cached_tokens":20}`, plain},
		{"oversize", "openai", `"prompt_tokens_details":{"cached_tokens":9223372036854775807,"cache_write_tokens":20}`, plain},
		{"messages", "anthropic", `"input_tokens":40,"cache_read_input_tokens":40,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_5m_input_tokens":20}`, split},
		{"messages malformed split", "anthropic", `"input_tokens":60,"cache_read_input_tokens":40,"cache_creation_input_tokens":-20`, plain},
		{"generateContent", "gemini", `"cachedContentTokenCount":40`, read},
		{"generateContent invalid", "gemini", `"cachedContentTokenCount":110`, plain},
		{"generateContent malformed", "gemini", `"cachedContentTokenCount":[1]`, plain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b string
			switch tc.protocol {
			case "openai":
				b = `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":100,"completion_tokens":5,` + tc.part + `}}`
			case "gemini":
				b = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":3,"thoughtsTokenCount":2,` + tc.part + `}}`
			case "anthropic":
				b = `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"output_tokens":5,` + tc.part + `}}`
			}
			wire, _ := adapter(tc.protocol)
			answer, u, err := wire.answer([]byte(b), promptSpec{})
			if answer != "ok" || err != nil || u != tc.want {
				t.Fatalf("usage=%+v, error=%v", u, err)
			}
		})
	}
}

func TestCacheZeroProvenance(t *testing.T) {
	const chat = `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":20,"completion_tokens":5,`
	const sdk = `{"status":"failed","usage":{"input_tokens":20,"output_tokens":5,`
	for _, tc := range []struct {
		name        string
		wire        protocolAdapter
		reply       string
		read, write bool
	}{
		{"read", openAI{}, chat + `"prompt_tokens_details":{"cached_tokens":0}}}`, true, false},
		{"write", openAI{}, chat + `"prompt_tokens_details":{"cache_write_tokens":0}}}`, false, true},
		{"deepseek", openAI{}, chat + `"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":20}}`, true, false},
		{"no detail", openAI{}, chat + `"prompt_tokens_details":{}}}`, false, false},
		{"miss alone", openAI{}, chat + `"prompt_cache_miss_tokens":20}}`, false, false},
		{"null", openAI{}, chat + `"prompt_tokens_details":{"cached_tokens":null}}}`, false, false},
		{"malformed", openAI{}, chat + `"prompt_tokens_details":{"cached_tokens":"0"}}}`, false, false},
		{"invalid pair", openAI{}, chat + `"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":21}}}`, false, false},
		{"messages", anthropic{}, `{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":20,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`, true, true},
		{"generateContent", gemini{}, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":5,"cachedContentTokenCount":0}}`, true, false},
		{"sdk failed", agentSDK{}, sdk + `"cache_read_tokens":0}}`, true, false},
		{"sdk success", agentSDK{}, `{"status":"completed","output":"{}","usage":{"input_tokens":20,"output_tokens":5,"cache_write_tokens":0}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, err := tc.wire.answer([]byte(tc.reply), promptSpec{})
			if tc.name == "sdk failed" && err != ErrSDKRunFailed || tc.name != "sdk failed" && err != nil {
				t.Fatal(err)
			}
			if got.Input != 20 || got.Output != 5 || got.CacheRead != 0 || got.CacheWrite != 0 {
				t.Fatal("changed billing", got)
			}
			raw, err := json.Marshal(got.Normalized())
			var fields map[string]int
			var restored Usage
			if err != nil || json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &restored) != nil || restored != got {
				t.Fatal("lost usage on restart", string(raw), err)
			}
			_, read := fields["cache_read_tokens"]
			_, write := fields["cache_write_tokens"]
			if read != tc.read || write != tc.write || fields["cache_read_tokens"] != 0 || fields["cache_write_tokens"] != 0 {
				t.Fatal("wrong split coverage", string(raw))
			}
		})
	}
	var unknown Usage
	if json.Unmarshal([]byte(`{"prompt_tokens":0,"completion_tokens":0,"cache_read_tokens":0}`), &unknown) != nil || unknown != (Usage{}) {
		t.Fatal("empty receipt gained usage")
	}
	_, conflicted, err := (promptSpec{userBytes: 100}).meteredAnswer(openAI{}, []byte(chat+`"prompt_tokens":30,"prompt_tokens_details":{"cached_tokens":0}}}`))
	if err == nil || !conflicted.Estimated || conflicted.zeroRead || conflicted.zeroWrite {
		t.Fatal("ambiguous input must not count as reported cache", conflicted)
	}
}

func TestCacheUsageOnIncompleteResponse(t *testing.T) {
	_, u, err := (openAI{}).answer([]byte(`{"choices":[{"finish_reason":"length"}],"usage":{"prompt_tokens":123,"completion_tokens":45,"prompt_tokens_details":{"cached_tokens":25}}}`), promptSpec{})
	if err == nil || u != (Usage{Input: 123, Output: 45, CacheRead: 25}) {
		t.Fatal("lost usage from incomplete reply")
	}
	if tokenSum(math.MaxInt, 10) != math.MaxInt {
		t.Fatal("overflow")
	}
}

func TestCachePriceValidation(t *testing.T) {
	for _, invalid := range []float64{-1, 1e9 + 1, math.NaN(), math.Inf(1)} {
		for _, p := range []Profile{
			{CacheReadPrice: invalid}, {CacheWritePrice: invalid},
			{Fallback: &Fallback{Model: "other", CacheReadPrice: invalid}},
			{Fallback: &Fallback{Model: "other", CacheWritePrice: invalid}},
		} {
			if p.Validate() == nil {
				t.Fatal("accepted invalid primary or fallback cache rate")
			}
		}
	}
	p := Profile{CacheReadPrice: 0.25, CacheWritePrice: 2}
	if p.ValidateFor("openai") != nil || p.ValidateFor("anthropic") != nil || p.ValidateFor("gemini") == nil {
		t.Fatal("cache write capability")
	}
	p.CacheWritePrice = 0
	if p.ValidateFor("gemini") != nil {
		t.Fatal("cache read capability")
	}
}
