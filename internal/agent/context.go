package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

func safePath(name string) bool {
	return fs.ValidPath(name) && name != "." && len(name) <= 512 &&
		!strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// This is a last line of defense for common credential files, not secret
// detection. The repository owner controls the source allowlist upstream.
func visible(name string) bool {
	if !safePath(name) {
		return false
	}
	name = strings.ToLower(name)
	for _, part := range strings.Split(name, "/") {
		switch part {
		case ".git", ".ssh", ".aws", ".gnupg", ".kube", ".npmrc", ".netrc", ".pypirc", "id_rsa", "id_ed25519", "credentials.json", "secrets.json":
			return false
		}
		if strings.HasPrefix(part, ".env") {
			return false
		}
	}
	switch path.Ext(name) {
	case ".key", ".pem", ".p12", ".pfx", ".jks":
		return false
	}
	return !strings.HasPrefix(name, ".github/workflows/")
}

func text(s string) bool {
	return !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

// ContextFileEligible applies the agent's path and text filters to a file
// from the current repository snapshot. Repository grants are checked upstream.
func ContextFileEligible(name, body string) bool {
	return visible(name) && text(body)
}

// clip cuts on a UTF-8 boundary. max is in bytes.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

type request struct {
	Title            string            `json:"title"`
	Description      string            `json:"description"`
	Feedback         string            `json:"feedback,omitempty"`
	Advice           string            `json:"advice,omitempty"`
	Allowed          []string          `json:"allowed_paths,omitempty"`
	Files            map[string]string `json:"file_excerpts,omitempty"`
	Changes          []change          `json:"changes,omitempty"`
	goalContextFiles int               // local accounting only
}

// MaxAdviceBytes includes the role labels and separators in the handoff.
const MaxAdviceBytes = 16 << 10

// MaxFeedbackBytes includes all reviewer names, messages and separators.
// The complete handoff must also fit the context of each applicable role.
const MaxFeedbackBytes = 16 << 10

// Keep the old 4 KiB feedback-plus-excerpt window for ordinary retries.
// Only the previous diff is optional. Never displace a reviewer's feedback.
func (t *Task) IncludePreviousAttempt(diff string) {
	const header = "\nPrevious attempt (regenerate full solution against current base):\n"
	room := 4096 - len(t.Feedback) - len(header)
	if t.Feedback != "" && diff != "" && room > 0 {
		if excerpt := clip(diff, room); excerpt != "" {
			t.Feedback += header + excerpt
		}
	}
}

func taskRequest(t Task) (request, error) {
	// A manual description may contain 4000 four-byte code points.
	// Preserve the full instruction, including acceptance criteria at
	// the end. The serialized request must still fit the chosen profile.
	if len(t.Description) > 16<<10 || !text(t.Description) || len(t.Feedback) > MaxFeedbackBytes || !text(t.Feedback) {
		return request{}, ErrTaskContext
	}
	// Keep advice as a distinct untrusted data field. Never promote it to
	// system text or silently discard an expert's evaluation to fit context.
	if len(t.Advice) > MaxAdviceBytes || !text(t.Advice) {
		return request{}, fmt.Errorf("task advice must be UTF-8 text up to 16 KiB")
	}
	return request{
		Title:       clip(t.Title, 1024),
		Description: t.Description,
		Feedback:    t.Feedback,
		Advice:      t.Advice,
		Allowed:     t.Allowed,
	}, nil
}

// ErrTaskContext marks a local input limit, before any provider request.
var ErrTaskContext = errors.New("任务内容超出模型上下文限制，请精简任务或补丁，或调大对应角色的上下文上限")

// TaskOutputLimit is shared by generation, admission and SDK preflight.
// Standalone goal decomposition has a separate maximum.
func (p Profile) TaskOutputLimit(stage string) int {
	if p.MaxTokens > 0 {
		return p.MaxTokens
	}
	switch stage {
	case "plan":
		return 2048
	case "code":
		return 8192
	case "review":
		return 1536
	}
	return 0
}

func (p Profile) taskSpec(stage string) (promptSpec, error) {
	limit := p.TaskOutputLimit(stage)
	switch stage {
	case "plan":
		return p.prepare(planningPrompt, proposalBytes, limit)
	case "code":
		return p.prepare(codingPrompt, proposalBytes, limit)
	case "review":
		return p.prepare(reviewPrompt, reviewBytes, limit)
	default:
		return promptSpec{}, errors.New("unknown task stage")
	}
}

// CheckTaskContext accounts for the fixed instructions, effective operator
// prompt and JSON escaping before an earlier role spends any model budget.
// A nil patch checks the base request before writing. Once a patch is ready,
// use the same changed-region and serialization checks as the real review.
func (p Profile) CheckTaskContext(stage string, t Task, patch *Proposal) error {
	spec, err := p.taskSpec(stage)
	if err != nil {
		return err
	}
	if stage == "review" && patch != nil {
		_, err = reviewInput(t, *patch, spec.userBytes)
		return err
	}
	req, err := taskRequest(t)
	if err != nil {
		return err
	}
	if stage == "review" {
		// Even a one-byte addition in a one-byte path needs the JSON
		// envelope. No actual nonempty change can be smaller than this.
		req.Changes = []change{{Path: "a", After: "b"}}
		base, _ := json.Marshal(req)
		if len(base) > spec.userBytes {
			return ErrTaskContext
		}
		return nil
	}
	_, err = excerptBudget(req, spec.userBytes)
	return err
}

func excerptBudget(req request, userBytes int) (int, error) {
	base, _ := json.Marshal(req)
	left := userBytes - len(base) - 32
	if left < 1024 {
		return 0, ErrTaskContext
	}
	return left, nil
}

// Give preferred files precedence, then use filenames, task terms and
// observed failures to select relevant neighborhoods deterministically.
func rankFiles(t Task, req request) ([]string, map[string]int, map[string]int) {
	preferred := make(map[string]bool)
	for _, name := range t.Paths {
		preferred[name] = true
	}
	terms := strings.FieldsFunc(strings.ToLower(req.Title+" "+req.Description+" "+req.Feedback), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	keys := make(map[string]bool)
	for _, k := range terms {
		if len(k) >= 4 && len(k) <= 96 {
			keys[k] = true
		}
		if len(keys) >= 16 {
			break
		}
	}
	scores := make(map[string]int)
	offsets := make(map[string]int)
	var names []string
	for name, src := range t.Files {
		if !ContextFileEligible(name, src) {
			continue
		}
		names = append(names, name)
		if preferred[name] {
			scores[name] += 1000
		}
		for _, scope := range t.Allowed {
			if scope == name || (strings.HasSuffix(scope, "/") && strings.HasPrefix(name, scope)) {
				scores[name] += 12
				break
			}
		}
		lower := strings.ToLower(name)
		hits, best := 0, -1
		for k := range keys {
			if strings.Contains(lower, k) {
				scores[name] += 10
			}
		}
		for off := 0; off < len(src); {
			n := strings.IndexByte(src[off:], '\n') + 1
			if n == 0 {
				n = len(src) - off
			}
			fragment := strings.ToLower(src[off : off+n])
			local := 0
			for k := range keys {
				if strings.Contains(fragment, k) {
					local++
				}
			}
			if local > 0 && hits < 9 {
				hits++
			}
			if local > best {
				best = local
				offsets[name] = off
			}
			off += n
		}
		scores[name] += hits
	}
	// Only break ties. Neither a prior path nor its position can displace
	// a file with a stronger signal from the current task. Every eligible
	// file has a score, including those with zero hits.
	const maxDependencies = 8
	var priority map[string]int
	if len(t.DependencyPaths) != 0 {
		priority = make(map[string]int, maxDependencies)
		for _, name := range t.DependencyPaths {
			if _, ok := scores[name]; !ok || priority[name] != 0 {
				continue
			}
			priority[name] = maxDependencies - len(priority)
			if len(priority) == maxDependencies {
				break
			}
		}
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := names[i], names[j]
		if scores[a] == scores[b] {
			if priority[a] != priority[b] {
				return priority[a] > priority[b]
			}
			return a < b
		}
		return scores[a] > scores[b]
	})
	return names, offsets, priority
}

func codingInput(t Task, userBytes int) (request, error) {
	req, err := taskRequest(t)
	if err != nil {
		return req, err
	}
	left, err := excerptBudget(req, userBytes)
	if err != nil {
		return req, err
	}
	req.Files = make(map[string]string)
	names, offsets, priority := rankFiles(t, req)
	for _, name := range names {
		if left < 256 || len(req.Files) >= 48 {
			break
		}
		src := t.Files[name]
		limit := min(16<<10, left)
		for limit >= 128 {
			start := max(0, min(len(src)-limit, offsets[name]-limit/3))
			for start < len(src) && !utf8.RuneStart(src[start]) {
				start++
			}
			s := clip(src[start:], limit)
			pair, _ := json.Marshal(map[string]string{name: s})
			if len(pair) <= left {
				req.Files[name] = s
				if priority[name] != 0 {
					req.goalContextFiles++
				}
				left -= len(pair)
				break
			}
			limit /= 2
		}
	}
	if len(req.Files) == 0 {
		return req, fmt.Errorf("no eligible source files for coding")
	}
	return req, nil
}

type change struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// ReviewInputOverflow marks a request beyond the largest supported context.
const ReviewInputOverflow = (256 << 10) + 1

// MaxReviewInputBytes leaves space for the mandatory review instructions,
// even with the largest context and no additional operator guidance.
const MaxReviewInputBytes = ReviewInputOverflow - 1 - len(reviewPrompt)

// ReviewInputBytes measures the serialized user input without storing source
// excerpts. Callers supply the task as it will be presented to the reviewer.
// Sizes above 256 KiB saturate at ReviewInputOverflow.
func ReviewInputBytes(t Task, p Proposal) (int, error) {
	_, n, err := measureReviewInput(t, p, ReviewInputOverflow-1)
	return n, err
}

// CheckReviewInputBytes applies the current role's system prompt and context
// limit to a previously measured request. The live review still checks input.
func (p Profile) CheckReviewInputBytes(n int) error {
	spec, err := p.taskSpec("review")
	if err != nil {
		return err
	}
	if n <= 0 || n > spec.userBytes {
		return ErrTaskContext
	}
	return nil
}

func reviewInput(t Task, p Proposal, userBytes int) (request, error) {
	req, n, err := measureReviewInput(t, p, userBytes)
	if err == nil && n > userBytes {
		return request{}, ErrTaskContext
	}
	return req, err
}

// Trim only shared prefix/suffix. A valid but oversized request returns no
// partial payload and a size of limit+1. Invalid input remains an error.
func measureReviewInput(t Task, p Proposal, limit int) (request, int, error) {
	req, err := taskRequest(t)
	if err != nil {
		return req, 0, err
	}
	if len(p.Changes) == 0 || len(p.Changes) > 50 {
		return req, 0, fmt.Errorf("invalid review changeset size")
	}
	names := make([]string, 0, len(p.Changes))
	for name, b := range p.Changes {
		a := t.Files[name]
		if !visible(name) || !text(a) || !text(b) || a == b || b == "" {
			return req, 0, fmt.Errorf("invalid file in changeset")
		}
		names = append(names, name)
	}
	sort.Strings(names)
	remaining := limit
	for _, name := range names {
		a, b := t.Files[name], p.Changes[name]
		i, j := 0, 0
		for i < min(len(a), len(b)) && a[i] == b[i] {
			i++
		}
		for j < min(len(a), len(b))-i && a[len(a)-1-j] == b[len(b)-1-j] {
			j++
		}
		start, trim := max(0, i-1024), max(0, j-1024)
		for start > 0 && !utf8.RuneStart(a[start]) {
			start--
		}
		for trim > 0 && (!utf8.RuneStart(a[len(a)-trim]) || !utf8.RuneStart(b[len(b)-trim])) {
			trim--
		}
		remaining -= len(a) + len(b) - 2*(start+trim)
		if remaining < 0 {
			return request{}, limit + 1, nil
		}
		req.Changes = append(req.Changes, change{name, a[start : len(a)-trim], b[start : len(b)-trim]})
	}
	encoded, _ := json.Marshal(req)
	if len(encoded) > limit {
		return request{}, limit + 1, nil
	}
	return req, len(encoded), nil
}
