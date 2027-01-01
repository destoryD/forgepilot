package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Adapters translate only the wire protocol. Endpoint selection, credentials,
// context limits, tool isolation and the final JSON contract stay in Client.
type protocolAdapter interface {
	authorize(http.Header, string)
	generate(Profile, promptSpec, string) (string, any)
	answer([]byte, promptSpec) (string, Usage, error)
	catalogQuery(cursor string) url.Values
}

type openAI struct{}
type anthropic struct{}
type gemini struct{}

func adapter(protocol string) (protocolAdapter, error) {
	switch protocol {
	case "", "openai":
		return openAI{}, nil
	case "anthropic":
		return anthropic{}, nil
	case "gemini":
		return gemini{}, nil
	case ProtocolAgentSDK:
		return agentSDK{}, nil
	}
	return nil, errors.New("model protocol must be openai, anthropic, gemini or agent_sdk")
}

func ValidateProtocol(protocol string) error {
	_, err := adapter(protocol)
	return err
}

// ModelID normalizes Gemini resource names into IDs shown by Catalog.
func ModelID(protocol, model string) string {
	if protocol == "gemini" {
		return strings.TrimPrefix(model, "models/")
	}
	return model
}

// Gemini uses the ID as a single URL path segment. Escapes, dot segments,
// fragments, additional RPC selectors and query strings must not be allowed.
var geminiID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func (p Profile) ValidateFor(protocol string) error {
	if err := ValidateProtocol(protocol); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if protocol == ProtocolAgentSDK {
		return p.validateAgentSDK()
	}
	if protocol == "anthropic" || protocol == "gemini" {
		if p.TokenField != "" || p.Reasoning != "" {
			return fmt.Errorf("%s requires token_field and reasoning_effort to be empty", protocol)
		}
	}
	if protocol == "anthropic" {
		if p.Temperature != nil && (*p.Temperature > 1 || p.TopP != nil) {
			return errors.New("anthropic allows only one of temperature (0-1) and top_p")
		}
		if p.ResponseFormat == "json_object" {
			return errors.New("anthropic requires response_format to be empty or text")
		}
	}
	if protocol == "gemini" {
		if p.CacheWritePrice > 0 {
			return errors.New("gemini generateContent does not report cache write tokens")
		}
		if p.Model != "" && !geminiID.MatchString(ModelID(protocol, p.Model)) {
			return errors.New("gemini needs an ID or models/ID with only letters, digits, dots, dashes and underscores")
		}
	}
	return nil
}

var errIncomplete = errors.New("model did not return a complete answer")

func (openAI) authorize(h http.Header, key string) {
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
}

func (openAI) generate(p Profile, spec promptSpec, user string) (string, any) {
	out := p.generation(spec.maxTokens)
	out["model"] = p.Model
	out["messages"] = []map[string]string{
		{"role": "system", "content": spec.system},
		{"role": "user", "content": user},
	}
	return "chat/completions", out
}

func (openAI) answer(b []byte, spec promptSpec) (string, Usage, error) {
	var wire struct {
		Usage   chatUsage
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Content      string
				Refusal      string
				ToolCalls    []json.RawMessage `json:"tool_calls"`
				FunctionCall *json.RawMessage  `json:"function_call"`
			}
		}
	}
	err := json.Unmarshal(b, &wire)
	u := wire.Usage.tokens(spec)
	if countErr := checkCounts(wire.Usage.Input, wire.Usage.Output); countErr != nil {
		return "", u, countErr
	}
	if err != nil || len(wire.Choices) != 1 {
		return "", u, errors.New("expected one chat completion")
	}
	choice := wire.Choices[0]
	if choice.Finish != "" && choice.Finish != "stop" || choice.Message.Refusal != "" || len(choice.Message.ToolCalls) > 0 || choice.Message.FunctionCall != nil {
		return choice.Message.Content, u, errIncomplete
	}
	return choice.Message.Content, u, nil
}

func (openAI) catalogQuery(string) url.Values { return nil }

func (anthropic) authorize(h http.Header, key string) {
	h.Set("Anthropic-Version", "2023-06-01")
	if key != "" {
		h.Set("X-Api-Key", key)
	}
}

func (anthropic) generate(p Profile, spec promptSpec, user string) (string, any) {
	out := map[string]any{
		"system":     spec.system,
		"model":      p.Model,
		"messages":   []map[string]string{{"role": "user", "content": user}},
		"max_tokens": spec.maxTokens,
	}
	if p.Temperature != nil {
		out["temperature"] = *p.Temperature
	}
	if p.TopP != nil {
		out["top_p"] = *p.TopP
	}
	return "messages", out
}

func (anthropic) answer(b []byte, spec promptSpec) (string, Usage, error) {
	var wire struct {
		Stop    string `json:"stop_reason"`
		Content []struct{ Type, Text string }
		Usage   struct {
			Input   meterCount `json:"input_tokens"`
			Output  meterCount `json:"output_tokens"`
			Created meterCount `json:"cache_creation_input_tokens"`
			Read    meterCount `json:"cache_read_input_tokens"`
		}
	}
	decodeErr := json.Unmarshal(b, &wire)
	m := wire.Usage
	u := messageTokens(m.Input, m.Output, m.Read, m.Created)
	// Read and creation counts are additive. They cannot establish the
	// missing ordinary input, even when their sum happens to be positive.
	if u.Input > 0 && (!m.Input.present || m.Input.value < 0) {
		u.Input = max(u.Input, spec.inputReserve())
		u.Estimated = true
	}
	// Cache reads and writes are additive input counters on Messages.
	m.Input.repeated = m.Input.repeated || m.Read.repeated || m.Created.repeated
	if countErr := checkCounts(m.Input, m.Output); countErr != nil {
		return "", u, countErr
	}
	if decodeErr != nil {
		return "", u, errIncomplete
	}
	var out strings.Builder
	for _, block := range wire.Content {
		switch block.Type {
		case "text":
			out.WriteString(block.Text)
		case "thinking", "redacted_thinking":
			// Neither expose nor interpret internal deliberation.
		default:
			return "", u, errIncomplete
		}
	}
	if wire.Stop != "end_turn" || out.Len() == 0 {
		return out.String(), u, errIncomplete
	}
	return out.String(), u, nil
}

func (anthropic) catalogQuery(cursor string) url.Values {
	query := url.Values{"limit": {"100"}}
	if cursor != "" {
		query.Set("after_id", cursor)
	}
	return query
}

func (gemini) authorize(h http.Header, key string) {
	if key != "" {
		h.Set("X-Goog-Api-Key", key)
	}
}

func (gemini) generate(p Profile, spec promptSpec, user string) (string, any) {
	generation := map[string]any{"maxOutputTokens": spec.maxTokens}
	if p.ResponseFormat != "text" {
		generation["responseMimeType"] = "application/json"
	}
	if p.Temperature != nil {
		generation["temperature"] = *p.Temperature
	}
	if p.TopP != nil {
		generation["topP"] = *p.TopP
	}
	parts := func(s string) []map[string]string { return []map[string]string{{"text": s}} }
	return "models/" + ModelID("gemini", p.Model) + ":generateContent", map[string]any{
		"systemInstruction": map[string]any{"parts": parts(spec.system)},
		"contents":          []map[string]any{{"role": "user", "parts": parts(user)}},
		"generationConfig":  generation,
	}
}

func (gemini) answer(b []byte, spec promptSpec) (string, Usage, error) {
	var wire struct {
		Candidates []struct {
			FinishReason string
			Content      struct {
				Parts []struct {
					Text                string
					Thought             bool
					FunctionCall        json.RawMessage
					ExecutableCode      json.RawMessage
					CodeExecutionResult json.RawMessage
				}
			}
		}
		UsageMetadata struct {
			PromptTokenCount, CandidatesTokenCount, ThoughtsTokenCount meterCount
			CachedContentTokenCount                                    cacheCount
		}
	}
	decodeErr := json.Unmarshal(b, &wire)
	m := wire.UsageMetadata
	u := Usage{Input: m.PromptTokenCount.value, Output: tokenSum(m.CandidatesTokenCount.value, m.ThoughtsTokenCount.value)}
	// A reported thought count alone is only a lower bound. Differentiate
	// a missing candidate count from an explicit zero.
	if u.Output > 0 && (!m.CandidatesTokenCount.present || m.CandidatesTokenCount.value < 0) {
		u.Output = max(u.Output, spec.maxTokens)
		u.Estimated = true
	}
	if !m.CachedContentTokenCount.invalid {
		u.CacheRead = m.CachedContentTokenCount.value
		u = u.reportedCache(m.CachedContentTokenCount.set, false).Normalized()
	}
	m.CandidatesTokenCount.repeated = m.CandidatesTokenCount.repeated || m.ThoughtsTokenCount.repeated
	m.CandidatesTokenCount.malformed = m.CandidatesTokenCount.malformed || m.ThoughtsTokenCount.malformed
	if countErr := checkCounts(m.PromptTokenCount, m.CandidatesTokenCount); countErr != nil {
		return "", u, countErr
	}
	if decodeErr != nil || len(wire.Candidates) != 1 {
		return "", u, errIncomplete
	}
	candidate := wire.Candidates[0]
	var out strings.Builder
	for _, part := range candidate.Content.Parts {
		if part.FunctionCall != nil || part.ExecutableCode != nil || part.CodeExecutionResult != nil {
			return "", u, errIncomplete
		}
		if !part.Thought {
			out.WriteString(part.Text)
		}
	}
	if candidate.FinishReason != "STOP" || out.Len() == 0 {
		return out.String(), u, errIncomplete
	}
	return out.String(), u, nil
}

func (gemini) catalogQuery(cursor string) url.Values {
	query := url.Values{"pageSize": {"100"}}
	if cursor != "" {
		query.Set("pageToken", cursor)
	}
	return query
}
