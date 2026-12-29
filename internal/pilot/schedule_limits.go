package pilot

import (
	"encoding/json"
	"errors"
	"time"
)

// An omitted limit means inheritance. A submitted zero explicitly clears a
// previous cap. Keep the distinction through request and old-schema checks.
type scheduleLimit struct {
	value int
	set   bool
}

const maxScanTasks = 10000

type workflowScanLimit int

var errScheduleLimit = errors.New("每次新增任务上限须为 0 至 10000 的整数")

// A null must not silently clear a previously configured global cap.
func (l *workflowScanLimit) UnmarshalJSON(raw []byte) error {
	var n *int
	if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 || *n > maxScanTasks {
		return errScheduleLimit
	}
	*l = workflowScanLimit(*n)
	return nil
}

func (l *scheduleLimit) UnmarshalJSON(raw []byte) error {
	var n workflowScanLimit
	if err := n.UnmarshalJSON(raw); err != nil {
		return err
	}
	*l = scheduleLimit{value: int(n), set: true}
	return nil
}

func (l scheduleLimit) MarshalJSON() ([]byte, error) { return json.Marshal(l.value) }

func (l scheduleLimit) valid() bool {
	return l.value >= 0 && l.value <= maxScanTasks && (l.value == 0 || l.set)
}

func stricterScanLimit(a, b int) int {
	if a == 0 || b > 0 && b < a {
		return b
	}
	return a
}

func (e *Engine) scheduleRevision(s Schedule, settings string) string {
	// Include execution, enablement and global setting changes. Exclude
	// wall-clock projections such as Next, which can change without a write.
	return digest([]any{e.started, settings, s})
}

// Matching plans share one scan. Freeze the strictest applicable limit
// before any reads, so insertion order and concurrent edits of a second
// plan cannot turn a one-task scan into an unrestricted one. Persist every
// participant's minute even if the leader is later removed by a user.
func (e *Engine) claimMatchingSchedules(s Schedule, minute time.Time) int {
	limit := stricterScanLimit(int(e.cfg.Workflow.effective().ScanLimit), s.MaxNewTasks.value)
	for i := range e.db.Schedules {
		peer := &e.db.Schedules[i]
		if peer.ID == s.ID || peer.Repo != s.Repo || peer.Base != s.Base || peer.Source != s.Source ||
			!peer.Enabled || peer.cancel != nil || !minute.After(peer.Updated) || !minute.After(peer.LastMinute) {
			continue
		}
		p, err := parseCron(peer.Cron)
		if err == nil && p.matches(minute) {
			limit = stricterScanLimit(limit, peer.MaxNewTasks.value)
			peer.LastMinute, peer.LastStatus, peer.LastError, peer.LastAdded = minute, "coalesced", "", 0
		}
	}
	return limit
}
