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

func (s promptSpec) meteredAnswer(wire protocolAdapter, b []byte) (string, Usage, error) {
	content, u, err := wire.answer(b)
	conflict, ok := err.(conflictingCounts)
	if !ok {
		return content, u, err
	}
	// Match pilot's per-role token reserve only on the disputed dimension.
	// A higher observation survives. An ambiguous input gets no cache discount.
	if conflict.input {
		u.Input = max(u.Input, s.userBytes+len(s.system)+2656)
		u.CacheRead, u.CacheWrite = 0, 0
		u.zeroRead, u.zeroWrite = false, false
	}
	if conflict.output {
		u.Output = max(u.Output, s.maxTokens)
	}
	u.Estimated = true
	return "", u, &uncertainResultError{conflict}
}
