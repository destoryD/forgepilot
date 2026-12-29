package pilot

import (
	"strings"
	"testing"
)

func TestPublicationBindsFullContent(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	task := e.db.Tasks[0]
	task.Title += " @nobody"
	f.issueTitle = "fix y @nobody"
	if !e.step(t.Context()) {
		t.Fatal("not claimed")
	}
	p := e.db.Pending[task.ID]
	if task.JournalDigest == "" || !strings.Contains(p.Body, "Related issue: #9") || strings.Contains(p.Title, "@") {
		t.Fatal("incomplete publication")
	}
	// Altering the JSON body cannot be detected by comparing the patch alone.
	p.Body = "different"
	e.db.Pending[task.ID] = p
	if e.Decide(task.ID, task.ApprovalID, "approve", "") == nil || e.validateState() == nil || len(f.publications) > 0 {
		t.Fatal("mismatched body accepted")
	}
}
