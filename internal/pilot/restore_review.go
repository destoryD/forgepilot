package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"time"
)

var (
	ErrRestoreRequired = errors.New("实仓备份还原后需先由管理员核对 GitHub、账单和任务队列")
	errRestoreInvalid  = errors.New("invalid live restore review")
	restoreID          = regexp.MustCompile("^[a-f0-9]{32}$")
)

// The outer schema must reject a pre-v7 controller even during the window
// between the offline volume replacement and the first new startup. Encode
// the original schema plus one in memory so an explicit v0 differs from an
// absent field. Apply the original version's checks and migrations in memory.
type restoreSchema int

func (s *restoreSchema) UnmarshalJSON(raw []byte) error {
	var v *int
	if json.Unmarshal(raw, &v) != nil || v == nil || *v < 0 || *v > stateSchema {
		return errRestoreInvalid
	}
	*s = restoreSchema(*v + 1)
	return nil
}

func (s restoreSchema) MarshalJSON() ([]byte, error) {
	return json.Marshal(int(s) - 1)
}

func (s *State) unwrapRestore() bool {
	if s.RestoreSource == 0 {
		return !s.needsReview() || s.Schema >= 7
	}
	if !s.needsReview() || s.Schema < 7 || s.Schema > stateSchema || int(s.RestoreSource)-1 > s.Schema {
		return false
	}
	s.Schema = int(s.RestoreSource) - 1
	s.RestoreSource = 0
	return true
}

// RestoreReview exists only between an explicit offline live restore and
// administrator acknowledgement. Restarts and ordinary upgrades never create
// it. Preserve the source counters even after UTC rollover and crash recovery.
type RestoreReview struct {
	ID          string  `json:"id"`
	Source      string  `json:"source_sha256"`
	RestoredAt  string  `json:"restored_at"`
	Webhooks    int64   `json:"webhooks"`
	Interrupted int64   `json:"interrupted_calls"`
	Spent       float64 `json:"spent_usd"`
}

func (r RestoreReview) valid() bool {
	const layout = "2006-01-02T15:04:05Z"
	t, err := time.Parse(layout, r.RestoredAt)
	return err == nil && t.Year() > 0 && !t.IsZero() && r.RestoredAt == t.Format(layout) &&
		restoreID.MatchString(r.ID) && accessDigest.MatchString(r.Source) && r.Webhooks >= 0 && r.Interrupted >= 0 && r.Spent >= 0 && !math.IsInf(r.Spent, 0) && !math.IsNaN(r.Spent)
}

// A value (not a pointer) makes an explicit null distinguishable from an
// absent review. Never interpret a damaged review as permission to resume.
func (r *RestoreReview) UnmarshalJSON(raw []byte) error {
	type record RestoreReview
	var value record
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 6 || json.Unmarshal(raw, &value) != nil || !RestoreReview(value).valid() {
		return errRestoreInvalid
	}
	for key, v := range fields {
		if _, ok := stateFields["pilot.RestoreReview"][key]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errRestoreInvalid
		}
	}
	*r = RestoreReview(value)
	return nil
}

func (s *State) needsReview() bool { return s.RestoreReview != (RestoreReview{}) }

func (e *Engine) quarantineRestoredWork() {
	if !e.db.needsReview() {
		return
	}
	for i := range e.db.Webhooks {
		d := &e.db.Webhooks[i]
		if d.active() {
			d.Status = "unavailable"
			d.Next = time.Time{}
		}
	}
	for _, t := range e.db.Tasks {
		// An offline backup predates any later rejection, merge or cancellation.
		// Queued publications require a task-specific decision after global review.
		if _, pending := e.db.Pending[t.ID]; pending && t.Status == "queued" && !t.Paused {
			t.Paused = true
			t.move("queued", "还原的发布任务已单独暂停，请核对远端分支与 PR，再决定是否恢复排队")
		}
		if t.ManualRepair {
			t.ManualRepair = false
			t.Paused = true
			t.move("queued", "已清除备份中的手动返修授权，任务单独暂停。恢复后将重新检查当前反馈")
		}
		if t.Status == "queued" && !t.Paused && (t.Attempt > 0 || len(t.Calls) > 0 || t.Cost > 0) {
			t.Paused = true
			t.move("queued", "备份中已有执行记录，任务单独暂停。请核对已完成的工作与模型账单，恢复排队可能再次产生费用")
		}
	}
}

type RestoreInfo struct {
	Required bool `json:"required"`
	*RestoreReview
	Queued       int `json:"queued"`
	Approvals    int `json:"approvals"`
	Publications int `json:"publications"`
}

type RestoreConfirmation struct {
	ID      string `json:"id"`
	GitHub  bool   `json:"github_checked"`
	Billing bool   `json:"billing_checked"`
	Queue   bool   `json:"queue_checked"`
}

func (e *Engine) RestoreStatus() RestoreInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.restoreStatusLocked()
}

func (e *Engine) restoreStatusLocked() RestoreInfo {
	if !e.db.needsReview() {
		return RestoreInfo{}
	}
	r := e.db.RestoreReview
	info := RestoreInfo{Required: true, RestoreReview: &r}
	// This ID changes with each restore, queue mutation or policy edit. Do
	// not expose the private restore nonce, or bind to read-only API activity.
	type entry struct {
		ID, Status, Digest, Approval string
		Paused, Prioritized          bool
		Updated                      time.Time
	}
	queue := make([]entry, 0, len(e.db.Tasks))
	for _, t := range e.db.Tasks {
		switch t.Status {
		case "queued":
			info.Queued++
		case "awaiting_approval":
			info.Approvals++
		}
		if _, ok := e.db.Pending[t.ID]; ok && t.Status != "awaiting_approval" {
			info.Publications++
		}
		queue = append(queue, entry{t.ID, t.Status, t.JournalDigest, t.ApprovalID, t.Paused, t.Prioritized, t.Updated})
	}
	r.ID = digest([]any{r, e.revision(), queue, e.db.Proofs, e.db.Bindings, e.db.Schedules})[:32]
	return info
}

// Acknowledgement and audit must reach the same state replacement. A
// separate pause(false) is still required before any worker can dispatch.
func (e *Engine) ConfirmRestore(input RestoreConfirmation) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return accessWriteError
	}
	if e.db.Mode != "live" || !e.db.Paused || !e.db.needsReview() || !input.GitHub || !input.Billing || !input.Queue ||
		!restoreID.MatchString(input.ID) || input.ID != e.restoreStatusLocked().ID {
		return errors.New("请重新读取还原记录并逐项核对 GitHub、账单和任务队列")
	}
	before := e.db.RestoreReview
	e.db.RestoreReview = RestoreReview{}
	if err := e.saveAccess(e.accessCopy(), AdminEntry(), "restore.confirm", ""); err != nil {
		e.db.RestoreReview = before
		return err
	}
	return nil
}
