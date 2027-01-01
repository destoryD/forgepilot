package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"forgepilot/internal/jsoncheck"
)

// ProtocolAgentSDK is a synchronous gateway to a deployed agent alias. The
// gateway owns the SDK; it cannot supply a new URL, tool or polling action.
const ProtocolAgentSDK = "agent_sdk"

// Only the bearer header and the read-only /models catalog follow OpenAI.
type agentSDK struct{ openAI }

var sdkAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}(@[0-9a-f]{64})?$`)

// A bound alias is one model ID throughout configuration, budgets, approvals
// and dispatch. Never fall back to its bare name when a binding disappears.
func BoundSDKAlias(id string) bool {
	return strings.Contains(id, "@") && sdkAlias.MatchString(id)
}

// ErrSDKBindingMismatch is a definite pre-dispatch stop. It is never
// returned for ambiguous responses or a run with known billing.
var ErrSDKBindingMismatch = errors.New("云端 Agent 绑定未通过，请重新读取目录并核对别名、参数与单价")

// These identify strict pre-dispatch rejections only. The wrapped HTTP
// status still controls key rotation, retry delays and fallback eligibility.
var (
	ErrSDKRejected    = errors.New("云端 Agent 拒绝请求，请核对网关凭据、别名和请求参数")
	ErrSDKUnavailable = errors.New("云端 Agent 暂时无法接收请求")
)

// Preserve status handling for the credential pool without exposing upstream
// text. One concrete rejection is distinct from a join of multiple errors.
type sdkRejection struct{ reason, cause error }

func (e *sdkRejection) Error() string        { return e.reason.Error() + ": " + e.cause.Error() }
func (e *sdkRejection) Unwrap() error        { return e.cause }
func (e *sdkRejection) Is(target error) bool { return target == e.reason }

// SDKRejection returns the reason only for a single definitive rejection.
// Mixed or uncertain outcomes must keep their original billing treatment.
func SDKRejection(err error) error {
	if UncertainResult(err) {
		return nil
	}
	for ; err != nil; err = errors.Unwrap(err) {
		if rejection, ok := err.(*sdkRejection); ok {
			return rejection.reason
		}
		if err == ErrSDKBindingMismatch {
			return err
		}
	}
	return nil
}

func ValidateSDKKey(key string) error {
	if key == "" || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return errors.New("agent_sdk requires a nonempty Bearer token")
	}
	return nil
}

func (p Profile) validateAgentSDK() error {
	// An unset role inherits its alias before dispatch.
	if p.Model != "" && !sdkAlias.MatchString(p.Model) {
		return errors.New("agent_sdk requires a 1–64 character alias starting with a letter or digit, optionally followed by @ and 64 lowercase hexadecimal digits")
	}
	if p.TokenField != "" || p.Reasoning != "" || p.ResponseFormat == "json_object" {
		return errors.New("agent_sdk requires empty token_field and reasoning_effort, and empty or text response_format")
	}
	if p.Temperature != nil && (*p.Temperature > 1 || p.TopP != nil) {
		return errors.New("agent_sdk allows only one of temperature (0–1) and top_p")
	}
	return nil
}

func (agentSDK) generate(p Profile, spec promptSpec, user string) (string, any) {
	body := map[string]any{
		"model": p.Model, "instructions": spec.system,
		"input": user, "max_output_tokens": spec.maxTokens,
	}
	if p.Temperature != nil {
		body["temperature"] = *p.Temperature
	}
	if p.TopP != nil {
		body["top_p"] = *p.TopP
	}
	return "runs", body
}

var sdkRunSchema = jsoncheck.New("run", jsoncheck.Records{
	"run":   {"status": "", "output": "", "usage": "usage"},
	"usage": {"input_tokens": "", "output_tokens": "", "cache_read_tokens": "", "cache_write_tokens": ""},
})

// ErrSDKRunFailed is a terminal run with known costs. A second submission
// (including an automatic full-task retry) would authorize new work.
var ErrSDKRunFailed = errors.New("agent_sdk run failed after dispatch")

// Preserve the terminal billing decision without exposing the provider's reply.
type sdkContentError string

func (e sdkContentError) Error() string { return string(e) }
func (sdkContentError) Unwrap() error   { return ErrSDKRunFailed }

var errSDKMeteredUnknown = &uncertainResultError{errors.New("agent_sdk reported usage without a confirmed result")}

// SDKMeteredUnknown identifies a complete, validated gateway receipt with
// no result. A joined error or incomplete response cannot prove a zero cost
// component. Never use this as permission to repeat a generation.
func SDKMeteredUnknown(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if err == errSDKMeteredUnknown {
			return true
		}
	}
	return false
}

func (agentSDK) answer(raw []byte, _ promptSpec) (string, Usage, error) {
	var run struct {
		Status string          `json:"status"`
		Output json.RawMessage `json:"output"`
		Usage  struct {
			Input  meterCount `json:"input_tokens"`
			Output meterCount `json:"output_tokens"`
			Read   meterCount `json:"cache_read_tokens"`
			Write  meterCount `json:"cache_write_tokens"`
		} `json:"usage"`
	}
	// Decode before rejecting extra fields to preserve reported usage. A
	// duplicate total is settled conservatively by promptSpec.meteredAnswer.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&run)
	m := run.Usage
	u := Usage{Input: m.Input.value, Output: m.Output.value}.Normalized()
	m.Input.repeated = m.Input.repeated || m.Read.repeated || m.Write.repeated
	if counts := checkCounts(m.Input, m.Output); counts != nil {
		if _, conflict := counts.(conflictingCounts); conflict {
			return "", u, counts
		}
		return "", u, &uncertainResultError{errIncomplete}
	}
	if err != nil || !sdkRunSchema.Object(raw, 3) || !m.Input.present || !m.Output.present ||
		m.Input.value <= 0 || m.Output.value < 0 || m.Read.seen && !m.Read.present || m.Write.seen && !m.Write.present ||
		m.Read.value < 0 || m.Write.value < 0 || m.Read.value > u.Input || m.Write.value > u.Input-m.Read.value {
		return "", u, &uncertainResultError{errIncomplete}
	}
	u.CacheRead, u.CacheWrite = m.Read.value, m.Write.value
	u = u.reportedCache(m.Read.present, m.Write.present)
	if run.Status == "failed" && run.Output == nil {
		return "", u, ErrSDKRunFailed
	}
	if run.Status == "unknown" && run.Output == nil {
		return "", u, errSDKMeteredUnknown
	}
	var content string
	if run.Status != "completed" || u.Output == 0 || json.Unmarshal(run.Output, &content) != nil || !jsoncheck.Request([]byte(content)) {
		return "", u, &uncertainResultError{errIncomplete}
	}
	return content, u, nil
}

func sdkBoundRequest(body []byte) bool {
	var job struct {
		Model string `json:"model"`
	}
	return json.Unmarshal(body, &job) == nil && BoundSDKAlias(job.Model)
}

// Only this exact rejection envelope certifies that no run was accepted.
// An explicit usage field, even null or zero, makes that claim ambiguous.
func sdkRejected(raw []byte) bool {
	var fields map[string]json.RawMessage
	var status string
	return jsoncheck.Request(raw) && json.Unmarshal(raw, &fields) == nil && len(fields) == 1 &&
		json.Unmarshal(fields["status"], &status) == nil && status == "rejected"
}
