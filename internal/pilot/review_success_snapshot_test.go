package pilot

import (
	"strings"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

// Capture real on-disk state between a settled review and the next Issue
// authorization. Never infer success by changing a historical rejection.
func TestReviewSuccessSnapshot(t *testing.T) {
	for _, mode := range []string{"single", "first", "repair", "fallback", "failed"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			task := e.db.Tasks[0]
			if mode == "repair" {
				f.reject = true
				repeatStep(t, e, task, "queued", 1)
				f.reject, task.Next = false, time.Time{}
			}
			checks := 3 // writer, reviewer, final Issue check
			if mode != "single" {
				cfg := `{"agents":{"specialists":[
					{"name":"QA","enabled":true,"when":"first","stage":"review","parallel":true,"depends_on":["审查"]},
					{"name":"Fix","enabled":true,"when":"repair","stage":"review","parallel":true,"depends_on":["审查"]}]}}`
				checks++
				if mode == "fallback" {
					cfg = strings.Replace(cfg, `"name":"QA"`, `"name":"QA","fallback":{"model":"standby"}`, 1)
					checks++
				}
				applyPolicy(t, e, cfg)
			}
			if mode == "failed" || mode == "fallback" {
				e.models = &partialRefusal{recorder: f} // second review times out, third succeeds
			}
			var partial, complete []byte
			e.forge = &checkedIssues{Forge: f, before: func(n int, _ *forge.Issue) error {
				if n == checks {
					complete = callSnapshot(t, e)
					return forge.ErrIssueChanged // end the original worker without publishing
				}
				if n == 3 {
					partial = callSnapshot(t, e)
				}
				return nil
			}}
			ctx, job := callJob(t, e)
			if err := e.execute(ctx, job, &result{}); err == nil || len(f.publications) != 0 {
				t.Fatal("missed the publication boundary")
			}
			if mode != "single" {
				x, _ := bootCallSnapshot(t, e, partial)
				if x.find(job.ID).Status != "queued" {
					t.Fatal("first wave mistaken for a complete review")
				}
			}
			if mode == "failed" {
				x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
				if complete != nil || task.Calls[len(task.Calls)-1].Status != "failed" || x.find(job.ID).Status != "queued" {
					t.Fatal("failed reviewer mistaken for a complete review")
				}
				return
			}
			db := readCallState(t, complete)
			before := db.Tasks[0]
			h := db.History[job.ID]
			a := h[len(h)-1]
			if before.Status != "reviewing" || a.Failure != "" || a.Review != "" || !a.Finished.IsZero() ||
				a.Calls != checks-1 || a.Cost <= 0 || len(db.Inflight)+len(db.Pending) != 0 {
				t.Fatal("expected a fully settled, unjournaled review")
			}
			x, next := bootCallSnapshot(t, e, complete)
			got := x.find(job.ID)
			status := got.Status
			got.Next = time.Time{}
			if x.step(t.Context()) || status != "failed" || got.Cost != before.Cost || x.db.Spent != db.Spent ||
				len(got.Calls) != len(before.Calls) || len(next.requested)+len(next.publications) != 0 {
				t.Fatalf("recovered=%s extra calls=%d cost increased=%t publications=%d", status,
					len(got.Calls)-len(before.Calls), got.Cost > before.Cost, len(next.publications))
			}
		})
	}
}

// The winning role set comes from the version at claim, even if an
// administrator edits the team while the last model is returning.
func TestReviewSuccessSnapshotSettings(t *testing.T) {
	for _, mode := range []string{"added", "removed", "expired", "old"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			extra := `{"agents":{"specialists":[{"name":"QA","enabled":true,"stage":"review","parallel":true,"depends_on":["审查"]}]}}`
			if mode == "removed" {
				applyPolicy(t, e, extra)
			}
			var raw []byte
			e.forge = &checkedIssues{Forge: f, before: func(n int, _ *forge.Issue) error {
				if n == 3 {
					if mode == "removed" {
						applyPolicy(t, e, `{"agents":{}}`)
					} else {
						applyPolicy(t, e, extra)
					}
					raw = callSnapshot(t, e)
					return forge.ErrIssueChanged
				}
				return nil
			}}
			ctx, job := callJob(t, e)
			if err := e.execute(ctx, job, &result{}); err == nil || raw == nil {
				t.Fatal("missed snapshot point")
			}
			db := readCallState(t, raw)
			if len(db.Pending)+len(db.Inflight) != 0 || len(db.Tasks[0].Calls) != 2 || len(db.Settings.History) == 0 {
				t.Fatal("wrong snapshot")
			}
			if mode == "expired" {
				db.Settings.History = nil
			}
			if mode == "old" {
				db.History[job.ID][0].SettingsAtClaim = attemptSettings{}
			}
			x, _ := bootCallSnapshot(t, e, encodeCallState(t, db))
			got := x.find(job.ID)
			if mode == "removed" {
				if got.Status != "queued" {
					t.Fatal("new role set treated a partial review as complete", got.Status)
				}
				return
			}
			if got.Status != "failed" || !strings.Contains(got.Error, "手动重试") ||
				strings.Contains(got.Error, "均已通过") != (mode == "added") {
				t.Fatal("incorrect recovery after settings change", got.Status, got.Error)
			}
			x, next := bootCallSnapshot(t, e, callSnapshot(t, x))
			if x.step(t.Context()) || len(next.requested)+len(next.publications) != 0 || x.db.Spent != db.Spent ||
				x.find(job.ID).Cost != got.Cost || len(x.find(job.ID).Calls) != len(got.Calls) {
				t.Fatal("a second restart changed the ledger or repeated generation")
			}
		})
	}
}
