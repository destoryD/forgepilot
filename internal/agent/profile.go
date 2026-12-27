package agent

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Profile is a per-role override. Routing and billing belong to the caller;
// Client uses only the generation, timeout, context and prompt settings.
type Profile struct {
	Model          string   `json:"model,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	Prompt         string   `json:"prompt,omitempty"`
	MaxTokens      int      `json:"max_tokens,omitempty"`
	ContextKiB     int      `json:"context_kib,omitempty"`
	Timeout        int      `json:"timeout_seconds,omitempty"`
	Temperature    *float64 `json:"temperature,omitempty"`
	TopP           *float64 `json:"top_p,omitempty"`
	Reasoning      string   `json:"reasoning_effort,omitempty"`
	TokenField     string   `json:"token_field,omitempty"`
	ResponseFormat string   `json:"response_format,omitempty"`
	InputPrice     float64  `json:"input_per_million_usd,omitempty"`
	OutputPrice    float64  `json:"output_per_million_usd,omitempty"`
}

func validName(s string) bool {
	return len(s) <= 256 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (p Profile) Validate() error {
	if !validName(p.Model) || !validName(p.Provider) {
		return errors.New("model and provider must be single-line UTF-8 names up to 256 bytes without surrounding spaces")
	}
	if !text(p.Prompt) || len(p.Prompt) > 6000 {
		return errors.New("prompt must be UTF-8 text up to 6000 bytes")
	}
	if p.MaxTokens < 0 || p.MaxTokens > 65536 {
		return errors.New("max_tokens must be between 0 and 65536")
	}
	if p.ContextKiB != 0 && (p.ContextKiB < 8 || p.ContextKiB > 256) {
		return errors.New("context_kib must be 0 or between 8 and 256")
	}
	if p.Timeout < 0 || p.Timeout > 1800 {
		return errors.New("timeout_seconds must be between 0 and 1800")
	}
	inRange := func(v, high float64) bool { return v >= 0 && v <= high }
	if p.Temperature != nil && !inRange(*p.Temperature, 2) {
		return errors.New("temperature must be between 0 and 2")
	}
	if p.TopP != nil && !inRange(*p.TopP, 1) {
		return errors.New("top_p must be between 0 and 1")
	}
	if !inRange(p.InputPrice, 1e9) || !inRange(p.OutputPrice, 1e9) {
		return errors.New("prices must be between 0 and 1e9 USD per million tokens")
	}
	switch p.Reasoning {
	case "", "minimal", "low", "medium", "high", "xhigh":
	default:
		return errors.New("invalid reasoning_effort")
	}
	switch p.TokenField {
	case "", "max_tokens", "max_completion_tokens":
	default:
		return errors.New("invalid token_field")
	}
	switch p.ResponseFormat {
	case "", "json_object", "text":
	default:
		return errors.New("invalid response_format")
	}
	return nil
}

type promptSpec struct {
	system    string
	userBytes int
	maxTokens int
	timeout   time.Duration
}

func (p Profile) prepare(system string, contextBytes, tokens int) (promptSpec, error) {
	if err := p.Validate(); err != nil {
		return promptSpec{}, err
	}
	if p.Prompt != "" {
		system += "\n\nAdditional operator guidance, subordinate to the fixed instructions above:\n" + p.Prompt +
			"\n\nKeep the original role, safety boundaries and exact JSON response contract."
	}
	if p.ContextKiB > 0 {
		contextBytes = p.ContextKiB << 10
	}
	if p.MaxTokens > 0 {
		tokens = p.MaxTokens
	}
	timeout := 3 * time.Minute
	if p.Timeout > 0 {
		timeout = time.Duration(p.Timeout) * time.Second
	}
	return promptSpec{system: system, userBytes: contextBytes - len(system), maxTokens: tokens, timeout: timeout}, nil
}

func (p Profile) generation(tokens int) map[string]any {
	key := p.TokenField
	if key == "" {
		key = "max_tokens"
	}
	out := map[string]any{key: tokens}
	if p.ResponseFormat != "text" {
		out["response_format"] = map[string]string{"type": "json_object"}
	}
	if p.Temperature != nil {
		out["temperature"] = *p.Temperature
	}
	if p.TopP != nil {
		out["top_p"] = *p.TopP
	}
	if p.Reasoning != "" {
		out["reasoning_effort"] = p.Reasoning
	}
	return out
}
