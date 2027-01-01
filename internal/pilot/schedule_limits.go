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

// A clock adjustment may put a previously claimed minute in the future.
// Even a disabled peer retains that claim until it is removed.
func scheduleMinuteClaimed(plans []Schedule, s Schedule, minute time.Time) bool {
	for _, other := range plans {
		if other.ID != s.ID && other.Repo == s.Repo && other.Base == s.Base &&
			other.Source == s.Source && other.LastMinute.Equal(minute) {
			return true
		}
	}
	return false
}

// Caller holds e.mu and has checked the leader. Match each peer's cron
// at this exact minute, not just its next run. A peer may run more often.
// Only the claim path may write through the returned pointers.
func scheduleGroup(plans []Schedule, s Schedule, minute time.Time, global int) (ScheduleGroup, []*Schedule) {
	limit := stricterScanLimit(global, s.MaxNewTasks.value)
	var peers []*Schedule
	for i := range plans {
		peer := &plans[i]
		if peer.ID == s.ID || peer.Repo != s.Repo || peer.Base != s.Base || peer.Source != s.Source ||
			!peer.Enabled || peer.cancel != nil || !minute.After(peer.Updated) || !minute.After(peer.LastMinute) {
			continue
		}
		p, err := parseCron(peer.Cron)
		if err == nil && p.matches(minute) {
			limit = stricterScanLimit(limit, peer.MaxNewTasks.value)
			peers = append(peers, peer)
		}
	}
	return ScheduleGroup{Plans: 1 + len(peers), EffectiveLimit: limit}, peers
}

// Freeze the strictest applicable limit before any reads, and persist every
// participant's minute even if the leader is later removed by a user.
func (e *Engine) claimMatchingSchedules(s Schedule, minute time.Time) int {
	group, peers := scheduleGroup(e.db.Schedules, s, minute, int(e.cfg.Workflow.effective().ScanLimit))
	for _, peer := range peers {
		peer.LastMinute, peer.LastStatus, peer.LastError, peer.LastAdded = minute, "coalesced", "", 0
		peer.LastAddedKnown = false
	}
	return group.EffectiveLimit
}
