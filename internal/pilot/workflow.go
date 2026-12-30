package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Workflow contains operator choices. Omitted fields retain defaults. An
// explicit zero disables the repeated-failure guard.
type Workflow struct {
	GoalContextFiles    goalFileCount     `json:"goal_context_files,omitempty"`
	PauseReviewFailure  reviewPause       `json:"pause_review_failure,omitempty"`
	RepeatFailureLimit  *int              `json:"repeat_failure_limit,omitempty"`
	RetryDelay          int               `json:"retry_delay_seconds,omitempty"`
	RetryCap            int               `json:"retry_cap_seconds,omitempty"`
	ScanTimeout         int               `json:"scan_timeout_seconds,omitempty"`
	PollTimeout         int               `json:"poll_timeout_seconds,omitempty"`
	TestTimeout         int               `json:"test_timeout_seconds,omitempty"`
	ScanLimit           workflowScanLimit `json:"scan_limit,omitempty"`
	BranchGroup         string            `json:"branch_group,omitempty"`
	TitlePrefix         string            `json:"pr_title_prefix,omitempty"`
	BodySuffix          string            `json:"pr_body_suffix,omitempty"`
	ManualCI            bool              `json:"manual_ci,omitempty"`
	ManualUnexplainedCI bool              `json:"manual_unexplained_ci,omitempty"`
	ManualReview        bool              `json:"manual_review,omitempty"`
	ManualConflict      bool              `json:"manual_conflict,omitempty"`
}

// Reject an explicit null instead of silently disabling a manual gate.
// The enclosing config already checks duplicates and field spelling.
func (w *Workflow) UnmarshalJSON(raw []byte) error {
	type plain Workflow
	v := struct {
		*plain
		ManualUnexplainedCI json.RawMessage `json:"manual_unexplained_ci"`
	}{plain: (*plain)(w)}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return err
	}
	return checkManualCIFlag(v.ManualUnexplainedCI, &w.ManualUnexplainedCI)
}

func checkManualCIFlag(raw json.RawMessage, flag *bool) error {
	if raw != nil && (string(raw) == "null" || json.Unmarshal(raw, flag) != nil) {
		return errors.New("manual_unexplained_ci 必须为布尔值")
	}
	return nil
}

var branchGroup = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_-]{0,47}$")

func (w *Workflow) validate() error {
	if w == nil {
		return nil
	}
	if w.GoalContextFiles > maxGoalContext {
		return errGoalContextLimit
	}
	if n := w.repeatLimit(); n != 0 && (n < 2 || n > 9) {
		return errors.New("相同补丁连续失败上限须为 2–9 次或 0（关闭）")
	}
	if w.RetryDelay < 0 || w.RetryDelay > 3600 || w.RetryCap < 0 || w.RetryCap > 86400 || w.ScanTimeout < 0 || w.ScanTimeout > 220 || w.PollTimeout < 0 || w.PollTimeout > 120 || w.TestTimeout < 0 || w.TestTimeout > 900 || w.ScanLimit < 0 || w.ScanLimit > maxScanTasks {
		return errors.New("工作流超时、重试或扫描上限超出范围")
	}
	v := w.effective()
	if v.RetryCap < v.RetryDelay {
		return errors.New("最大重试间隔不能低于初始间隔")
	}
	if w.BranchGroup != "" && !branchGroup.MatchString(w.BranchGroup) {
		return errors.New("分支分组必须以字母、数字或下划线开头，只可用字母、数字、下划线、短横线且最多 48 字符")
	}
	if len(w.TitlePrefix) > 80 || strings.IndexFunc(w.TitlePrefix, unicode.IsControl) >= 0 || len(w.BodySuffix) > 4000 || strings.ContainsRune(w.BodySuffix, 0) {
		return errors.New("PR 标题前缀应为不超过 80 字节的单行文本，正文附言最多 4000 字节")
	}
	return nil
}
func (w *Workflow) effective() Workflow {
	var v Workflow
	if w != nil {
		v = *w
	}
	if v.RetryDelay == 0 {
		v.RetryDelay = 5
	}
	if v.RetryCap == 0 {
		v.RetryCap = 320
	}
	if v.ScanTimeout == 0 {
		v.ScanTimeout = 180
	}
	if v.PollTimeout == 0 {
		v.PollTimeout = 45
	}
	if v.TestTimeout == 0 {
		v.TestTimeout = 900
	}
	return v
}
func (w *Workflow) delay(attempt int) time.Duration {
	v := w.effective()
	return time.Duration(min(v.RetryCap, v.RetryDelay<<min(17, max(0, attempt-1)))) * time.Second
}
func (w *Workflow) branch(id string) string {
	if w == nil || w.BranchGroup == "" {
		return "forgepilot/" + id
	}
	return "forgepilot/" + w.BranchGroup + "/" + id
}
func (w *Workflow) prefix() string {
	if w == nil || strings.TrimSpace(w.TitlePrefix) == "" {
		return ""
	}
	return strings.TrimSpace(w.TitlePrefix) + " "
}
func (w *Workflow) suffix() string {
	if w == nil || strings.TrimSpace(w.BodySuffix) == "" {
		return ""
	}
	return "\n\n" + strings.TrimSpace(w.BodySuffix)
}
func (w *Workflow) manual(state string) bool {
	return w != nil && (state == "failed" && w.ManualCI || state == "changes_requested" && w.ManualReview || state == "conflict" && w.ManualConflict)
}
