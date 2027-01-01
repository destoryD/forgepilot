package agent

import "encoding/json"

// A second field can occur in one usage object or in a later copy of that
// object. Let encoding/json handle provider field aliases in the original
// decode, but retain the largest reported count instead of the last one.
type meterCount struct {
	value                              int
	seen, repeated, malformed, present bool
}

func (m *meterCount) UnmarshalJSON(raw []byte) error {
	m.repeated, m.seen = m.seen, true
	if string(raw) == "null" {
		return nil
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		// Don't abort decoding before the other dimension has been read.
		m.malformed = true
		return nil
	}
	if !m.present || n > m.value {
		m.value = n
	}
	m.present = true
	return nil
}

type conflictingCounts struct{ input, output bool }

func (conflictingCounts) Error() string { return "ambiguous model token counts" }

func checkCounts(input, output meterCount) error {
	if input.repeated || output.repeated {
		return conflictingCounts{input.repeated, output.repeated}
	}
	if input.malformed || output.malformed {
		return errIncomplete
	}
	return nil
}

// A provider can report only an aggregate or a subset on a failed
// generation. These counters establish possible billing, not an input /
// output split. Never apply a cache discount or invent a split from them.
// meterCount keeps a positive observation even if a later copy is zero.
func reportedSubset(wire protocolAdapter, b []byte) bool {
	switch wire.(type) {
	case openAI:
		var r struct {
			Usage struct {
				Total meterCount `json:"total_tokens"`
				Hit   meterCount `json:"prompt_cache_hit_tokens"`
				Miss  meterCount `json:"prompt_cache_miss_tokens"`
				Input struct {
					Read  meterCount `json:"cached_tokens"`
					Write meterCount `json:"cache_write_tokens"`
				} `json:"prompt_tokens_details"`
				Output struct {
					Reasoning meterCount `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			}
		}
		_ = json.Unmarshal(b, &r)
		u := r.Usage
		return max(u.Total.value, u.Hit.value, u.Miss.value, u.Input.Read.value, u.Input.Write.value, u.Output.Reasoning.value) > 0
	case gemini:
		var r struct {
			UsageMetadata struct {
				TotalTokenCount, CachedContentTokenCount, ToolUsePromptTokenCount meterCount
			}
		}
		_ = json.Unmarshal(b, &r)
		u := r.UsageMetadata
		return max(u.TotalTokenCount.value, u.CachedContentTokenCount.value, u.ToolUsePromptTokenCount.value) > 0
	case anthropic:
		var r struct {
			Usage struct {
				Creation struct {
					Short meterCount `json:"ephemeral_5m_input_tokens"`
					Long  meterCount `json:"ephemeral_1h_input_tokens"`
				} `json:"cache_creation"`
			}
		}
		_ = json.Unmarshal(b, &r)
		return max(r.Usage.Creation.Short.value, r.Usage.Creation.Long.value) > 0
	}
	return false
}

func (s promptSpec) inputReserve() int {
	return s.userBytes + len(s.system) + 2656
}

func (s promptSpec) meteredAnswer(wire protocolAdapter, b []byte) (string, Usage, error) {
	content, u, err := wire.answer(b, s)
	conflict, ok := err.(conflictingCounts)
	if !ok {
		return content, u, err
	}
	// Match pilot's per-role token reserve only on the disputed dimension.
	// A higher observation survives. An ambiguous input gets no cache discount.
	if conflict.input {
		u.Input = max(u.Input, s.inputReserve())
		u.CacheRead, u.CacheWrite = 0, 0
		u.zeroRead, u.zeroWrite = false, false
	}
	if conflict.output {
		u.Output = max(u.Output, s.maxTokens)
	}
	u.Estimated = true
	return "", u, &uncertainResultError{conflict}
}
