package pilot

import (
	"fmt"
	"slices"
)

// Persist only a short digest and the consecutive count. Attempt history can
// be evicted or have truncated diffs, and must never decide if a retry runs.
type repeatState struct {
	Signature string `json:"signature"`
	Stage     string `json:"stage"`
	Count     int    `json:"count"`
}

func (w *Workflow) repeatLimit() int {
	if w == nil || w.RepeatFailureLimit == nil {
		return 2
	}
	return *w.RepeatFailureLimit
}

func (s repeatState) valid(t *Task) bool {
	if s == (repeatState{}) {
		return true
	}
	return (s.Stage == "test" || s.Stage == "review") && accessDigest.MatchString(s.Signature) &&
		s.Count >= 1 && s.Count < 9 && s.Count <= t.Attempt &&
		t.JournalDigest == "" && t.ApprovalID == "" &&
		slices.Contains([]string{"queued", "running", "testing", "reviewing"}, t.Status)
}

// A successful response explicitly requesting changes is different from a
// failed HTTP request. Keep the existing human-readable feedback intact.
type reviewRefusal struct{ role, feedback string }

func (r *reviewRefusal) Error() string { return "审查要求修改: " + r.feedback }

// Parallel reviewers return a joined error. A mixed failure (e.g. a refusal
// and a provider timeout) does not prove a repeatable rejection.
func rejectingRoles(err error) []string {
	var roles []string
	var visit func(error) bool
	visit = func(err error) bool {
		switch e := err.(type) {
		case *reviewRefusal:
			roles = append(roles, e.role)
			return true
		case interface{ Unwrap() []error }:
			children := e.Unwrap()
			for _, item := range children {
				if !visit(item) {
					return false
				}
			}
			return len(children) > 0
		case interface{ Unwrap() error }:
			return visit(e.Unwrap())
		default:
			return false
		}
	}
	if !visit(err) {
		return nil
	}
	slices.Sort(roles)
	return roles
}

// Called only after an actual, definitive failure. Re-run tests and review
// even when the patch is identical: the next outcome might be successful.
// Map keys are sorted by encoding/json. Omit free-form text, timestamps and
// model summaries, which can change while the actual edits remain identical.
func repeatedPatch(t Task, r Repo, sha string, changes map[string]string, stage string, roles []string) repeatState {
	if t.dispatch.Workflow.repeatLimit() == 0 || t.dispatch.Mode != "live" || sha == "" || len(changes) == 0 {
		return repeatState{}
	}
	key := digest([]any{"repeat-v1", t.ID, t.Repo, t.Base, sha, t.Number, t.Head, indexScope(r), r.Image, r.Command, changes, stage, roles})
	return repeatState{Signature: key, Stage: stage, Count: 1}
}

func (s repeatState) reason() string {
	if s.Stage == "review" {
		return "收到同一组审查角色的修改要求"
	}
	return "未通过沙箱测试"
}

func (s repeatState) progress() string {
	if s.Count < 2 {
		return ""
	}
	return fmt.Sprintf("相同补丁连续 %d 次%s · ", s.Count, s.reason())
}

type repeatedFailure struct {
	reason string
	cause  error
}

func (e *repeatedFailure) Error() string {
	return e.reason + "。请核对补丁和失败原因，调整后手动重试。原始失败信息 · " + e.cause.Error()
}
func (e *repeatedFailure) Unwrap() error { return e.cause }

// Called under the same lock as the final transition and cost settlement.
// A missing signature, including a timeout, resets the consecutive chain.
// The original attempt limit and all other admission controls still apply.
func (t *Task) observeFailure(next repeatState, limit int, cause error) error {
	last := t.Repetition
	t.Repetition = repeatState{}
	if limit == 0 || next.Signature == "" {
		return nil
	}
	if last.Signature == next.Signature && last.Stage == next.Stage {
		next.Count += last.Count
	}
	if next.Count >= limit {
		reason := fmt.Sprintf("基准和补丁未变，连续 %d 次%s，已停止自动重试", next.Count, next.reason())
		return &repeatedFailure{reason: reason, cause: cause}
	}
	t.Repetition = next
	return nil
}
