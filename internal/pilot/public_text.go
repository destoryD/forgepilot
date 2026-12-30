package pilot

import "slices"

const privateText = "内容已隐藏"

// Use the same suspect-text test as log search and execution history. Details
// keep the exact whitespace and length of ordinary messages. Never truncate
// first, since a partial credential could otherwise pass the check.
func publicText(s string) string {
	if s != "" && attemptSensitive.MatchString(s) {
		return privateText
	}
	return s
}

// Text fields repeat across many calls. Keep a small per-response cache,
// never a global map of potential secrets or unauthorized values.
type publicTextCache map[string]string

func (cache publicTextCache) text(s string) string {
	if safe, ok := cache[s]; ok {
		return safe
	}
	safe := publicText(s)
	if len(cache) < 256 && len(s) <= 4096 {
		cache[s] = safe
	}
	return safe
}

// A historical role, provider or model name can overlap a key loaded on
// restart. The same labels are also embedded in execution log messages.
// Check the original value before clipping, whitespace folding or caching.
func (e *Engine) redactCredential(s string) string {
	if e.containsModelCredential(s) {
		return privateText
	}
	return s
}

func (cache publicTextCache) call(e *Engine, c CallRecord) CallRecord {
	c.Name = cache.text(e.redactCredential(c.Name))
	c.Model = cache.text(e.redactCredential(c.Model))
	c.Provider = cache.text(e.redactCredential(c.Provider))
	c.Stage, c.Status = cache.text(c.Stage), cache.text(c.Status)
	return c
}

// Call and event slices are append-only. Copy only on the first redaction,
// before writing any element. Never modify a durable task or shared snapshot.
func (cache publicTextCache) calls(e *Engine, calls []CallRecord) []CallRecord {
	out := calls
	cloned := false
	for i, c := range calls {
		safe := cache.call(e, c)
		if safe != c {
			if !cloned {
				out = slices.Clone(calls)
				cloned = true
			}
			out[i] = safe
		}
	}
	return out
}

// Keep status and usage statistics for accounting, but no caller-controlled
// labels or model names on tasks outside the current path policy.
func hiddenCalls(calls []CallRecord) []CallRecord {
	out := slices.Clone(calls)
	for i := range out {
		c := &out[i]
		c.GoalContextFiles = 0
		c.ReviewRejected = false
		c.Name, c.Provider, c.Model, c.Stage = privateText, privateText, privateText, ""
		switch c.Status {
		case "ok", "failed", "simulated":
		default:
			c.Status = ""
		}
	}
	return out
}

func publicLabels(labels []string) []string {
	if !slices.ContainsFunc(labels, attemptSensitive.MatchString) {
		return labels
	}
	return slices.DeleteFunc(slices.Clone(labels), attemptSensitive.MatchString)
}

// Called only on a detached task snapshot. Do not rewrite approved patch
// bytes. Hidden patches are removed wholesale before this point.
func (cache publicTextCache) task(e *Engine, t *Task) {
	t.Title, t.Description = cache.text(t.Title), cache.text(t.Description)
	t.Error, t.Feedback, t.Summary = cache.text(t.Error), cache.text(t.Feedback), cache.text(t.Summary)
	t.Labels = publicLabels(t.Labels)
	if cache.text(t.PR) == privateText {
		t.PR = ""
	}
	t.Calls = cache.calls(e, t.Calls)
	cloned := false
	for i, row := range t.Logs {
		if safe := cache.text(e.redactCredential(row.Message)); safe != row.Message {
			if !cloned {
				t.Logs = slices.Clone(t.Logs)
				cloned = true
			}
			t.Logs[i].Message = safe
		}
	}
}
