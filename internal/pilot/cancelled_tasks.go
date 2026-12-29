package pilot

import "strings"

// A cancellation stops execution, not an already-published draft or a
// provider charge. Keep this identity across scans, manual submissions,
// archives and restarts. An active worker may still be settling a response;
// check it before looking at the durable accounting fields. Called with mu.
func (e *Engine) holdsTaskKey(t *Task) bool {
	if _, pending := e.db.Pending[t.ID]; pending || e.active[t.ID] != nil {
		return true
	}
	switch t.Status {
	case "closed", "merged":
		return t.Source != "manual"
	case "cancelled":
		if t.Number > 0 || t.PR != "" || t.Head != "" || t.Cost > 0 {
			return true
		}
		for _, call := range t.Calls {
			if call.Cost > 0 || call.Estimated {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// The copy form makes a manual task even for issues, goals and other
// non-manual sources. Match only the fields a user can actually copy.
// A different description is an intentional new manual request.
func (e *Engine) cancelledCopyKey(t *Task) string {
	if t.Source == "manual" || t.Status != "cancelled" || !e.holdsTaskKey(t) {
		return ""
	}
	return bulkManualKey(BulkTaskItem{Repo: t.Repo, Title: strings.TrimSpace(publicText(t.Title))})
}

func (e *Engine) sameCopyDescription(t *Task, description string) bool {
	normalize := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.ReplaceAll(s, "\r\n", "\n")
		return strings.ReplaceAll(s, "\r", "\n")
	}
	return !e.hideTaskContent(t, nil) && normalize(publicText(t.Description)) == normalize(description)
}

// Cancelled corrections may only observe the original PR reaching a terminal
// state. They must not adopt new instructions, issue a repair or be approved.
func (e *Engine) watchCancelledPR(t *Task, checked goalVisibility) bool {
	_, pending := e.db.Pending[t.ID]
	return t.Status == "cancelled" && t.Number > 0 && t.Head != "" && e.active[t.ID] == nil && !pending &&
		t.ApprovalID == "" && !e.disabled(t.Repo) && !e.hideTaskContent(t, checked)
}
