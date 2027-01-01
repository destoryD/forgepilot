package agent

import (
	"encoding/json"
	"math"
)

// Input always includes cache reads and writes. If the split is impossible,
// preserve the total and charge it as ordinary input.
func (u Usage) Normalized() Usage {
	u.Input = max(u.Input, 0)
	u.Output = max(u.Output, 0)
	if u.CacheRead < 0 || u.CacheWrite < 0 || u.CacheRead > u.Input || u.CacheWrite > u.Input-u.CacheRead {
		u.CacheRead, u.CacheWrite = 0, 0
		u.zeroRead, u.zeroWrite = false, false
	}
	return u
}

// Keep the provider's zero only alongside a real, positive input. In
// particular, an otherwise empty response still compares equal to Usage{}.
func (u Usage) reportedCache(read, write bool) Usage {
	empty := u.Input > 0 && u.CacheRead == 0 && u.CacheWrite == 0
	u.zeroRead, u.zeroWrite = empty && read, empty && write
	return u
}

// CacheReported distinguishes a valid zero from an omitted or invalid split.
func (u Usage) CacheReported() bool {
	u = u.Normalized()
	return u.Input > 0 && (u.CacheRead > 0 || u.CacheWrite > 0 || u.zeroRead || u.zeroWrite)
}

// Reuse the existing optional counters on disk and in public receipts.
// Never synthesize coverage on an older receipt with both members omitted.
type usageReceipt struct {
	Input  int  `json:"prompt_tokens"`
	Output int  `json:"completion_tokens"`
	Read   *int `json:"cache_read_tokens,omitempty"`
	Write  *int `json:"cache_write_tokens,omitempty"`
}

// CacheCounters returns the optional counters exactly as stored on a
// receipt. A nil counter is distinct from an explicitly reported zero.
func (u Usage) CacheCounters() (read, write *int) {
	if u.CacheRead != 0 || u.zeroRead {
		n := u.CacheRead
		read = &n
	}
	if u.CacheWrite != 0 || u.zeroWrite {
		n := u.CacheWrite
		write = &n
	}
	return read, write
}

func (u Usage) MarshalJSON() ([]byte, error) {
	r := usageReceipt{Input: u.Input, Output: u.Output}
	r.Read, r.Write = u.CacheCounters()
	return json.Marshal(r)
}

func (u *Usage) UnmarshalJSON(raw []byte) error {
	var r usageReceipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	v := Usage{Input: r.Input, Output: r.Output}
	if r.Read != nil {
		v.CacheRead = *r.Read
	}
	if r.Write != nil {
		v.CacheWrite = *r.Write
	}
	*u = v.reportedCache(r.Read != nil, r.Write != nil)
	return nil
}

// A malformed optional counter must not erase ordinary billable tokens.
type cacheCount struct {
	value        int
	set, invalid bool
}

func (c *cacheCount) UnmarshalJSON(raw []byte) error {
	if c.set || c.invalid {
		c.invalid = true
		return nil
	}
	if string(raw) == "null" {
		return nil
	}
	c.set = true
	if json.Unmarshal(raw, &c.value) != nil || c.value < 0 {
		c.value = 0
		c.invalid = true
	}
	return nil
}

// Never decode a protocol response into the persisted Usage type. In
// particular, undocumented flat fields cannot assign a cache discount.
type chatUsage struct {
	Input   meterCount      `json:"prompt_tokens"`
	Output  meterCount      `json:"completion_tokens"`
	Details json.RawMessage `json:"prompt_tokens_details"`
	Hit     cacheCount      `json:"prompt_cache_hit_tokens"`
	Miss    cacheCount      `json:"prompt_cache_miss_tokens"`
}

func (m chatUsage) tokens(spec promptSpec) Usage {
	u := Usage{Input: m.Input.value, Output: m.Output.value}.Normalized()
	var d struct {
		Read  cacheCount `json:"cached_tokens"`
		Write cacheCount `json:"cache_write_tokens"`
	}
	if len(m.Details) > 0 && json.Unmarshal(m.Details, &d) != nil {
		return u
	}
	if d.Read.invalid || d.Write.invalid || m.Hit.invalid || m.Miss.invalid {
		return u
	}
	// A DeepSeek cache hit is a second representation of the same subset.
	// A miss on that service is not evidence of a billable cache write.
	if m.Hit.set {
		if d.Read.set && d.Read.value != m.Hit.value {
			return u
		}
		d.Read = m.Hit
	}
	if m.Miss.set && (!d.Read.set || u.Input-d.Read.value != m.Miss.value) {
		return u
	}
	// Once the provider reports output, a missing input total must not
	// reprice a known write as ordinary input. Without either total, leave
	// the whole reserve intact. Never override a contradictory input total.
	if u.Output > 0 && (!m.Input.present || m.Input.value < 0) && d.Write.value > 0 {
		u.Input = max(spec.inputReserve(), tokenSum(d.Read.value, d.Write.value))
		u.Estimated = true
	}
	u.CacheRead, u.CacheWrite = d.Read.value, d.Write.value
	return u.reportedCache(d.Read.set, d.Write.set).Normalized()
}

func tokenSum(a, b int) int {
	a, b = max(0, a), max(0, b)
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

// Anthropic input_tokens excludes both cache categories.
func messageTokens(input, output, read, created meterCount) Usage {
	u := Usage{Output: output.value, Input: tokenSum(read.value, created.value)}
	u.Input = tokenSum(u.Input, input.value)
	// Valid cache components have independent prices. Retain them when
	// ordinary input is missing or invalid, before estimating the total.
	if !read.malformed && !created.malformed {
		u.CacheRead, u.CacheWrite = read.value, created.value
		u = u.reportedCache(read.present, created.present)
	}
	return u.Normalized()
}
