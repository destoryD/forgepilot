package pilot

type IssueQuery = LinkQuery

type issueRow struct {
	linkRow
	Paused bool   `json:"paused,omitempty"`
	Guard  string `json:"issue_guard,omitempty"`
	Number int    `json:"pr_number,omitempty"`
}

type issuePage struct {
	linkPage
	Issues []issueRow `json:"issues"`
}

// The group describes local work, not the remote Issue's current state.
// Repairs can retain a PR number while active, awaiting approval or failed.
func issueGroup(t *Task) string {
	if t.Source != "issue" || t.IssueNumber <= 0 {
		return ""
	}
	switch t.Status {
	case "queued", "running", "testing", "reviewing", "publishing":
		return "active"
	case "awaiting_approval":
		return "approval"
	case "pr_open", "merged", "closed":
		return "linked"
	case "failed", "cancelled":
		return t.Status
	}
	return ""
}

func (e *Engine) issuePage(page linkPage, rows []*Task) issuePage {
	issues := make([]issueRow, len(rows))
	for i, t := range rows {
		issues[i] = issueRow{linkRow: e.linkRow(t, issueGroup(t)), Paused: t.Paused, Guard: e.issueGuard(t)}
		if t.Number > 0 {
			issues[i].Number = t.Number
		}
	}
	return issuePage{page, issues}
}

// Count tasks individually so rescans of the same Issue remain visible.
func (e *Engine) QueryIssues(actor AccessEntry, q IssueQuery, prior string) (TaskView, error) {
	if q.Archived == "" {
		q.Archived = "false"
	}
	return e.queryLinks(actor, q, prior, linkIndex{
		name: "issues", group: issueGroup,
		counts: map[string]int{"all": 0, "active": 0, "approval": 0, "linked": 0, "failed": 0, "cancelled": 0},
	})
}
