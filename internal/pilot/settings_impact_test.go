package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func previewImpact(t *testing.T, e *Engine, req SettingsPatch, count int) SettingsImpact {
	t.Helper()
	impact, err := e.PreviewSettingsImpact(req)
	if err != nil || impact.Revision != req.Revision || impact.QueuedReviews != count || !accessDigest.MatchString(impact.ReviewGuard) {
		t.Fatalf("unexpected settings preview: %+v %v", impact, err)
	}
	raw, err := json.Marshal(impact)
	var fields map[string]any
	if err != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 3 || fields["revision"] != req.Revision ||
		fields["queued_reviews"] != float64(count) || fields["review_guard"] != impact.ReviewGuard {
		t.Fatal("preview must expose only version, count and guard")
	}
	return impact
}

func rejectImpact(t *testing.T, e *Engine, req SettingsPatch, guard string) {
	t.Helper()
	before, disk, tag := digest(e.db), callSnapshot(t, e), e.revisionPulse.tag
	req.ReviewGuard = guard
	if got, err := e.ApplySettings(req); !errors.Is(err, ErrSettingsImpactChanged) || got != (SettingsImpact{}) {
		t.Fatalf("expected a new confirmation, got %+v %v", got, err)
	}
	if before != digest(e.db) || tag != e.revisionPulse.tag || !bytes.Equal(disk, callSnapshot(t, e)) || e.revision() != req.Revision {
		t.Fatal("rejected change mutated state")
	}
}

func TestSettingsImpactConfirmedChange(t *testing.T) {
	for _, mode := range []string{"save", "reset", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			e, repo, m := failedReview(t)
			task := e.db.Tasks[0]
			original := digest(e.db.ReviewCandidates[task.ID])
			enqueueReview(t, e)
			req := policyPatch(t, e, `{"workers":3}`)
			reset := SettingsPatch{Revision: req.Revision, Reset: true}
			rollback := SettingsPatch{Revision: req.Revision, Rollback: e.db.Settings.History[0].ID}
			switch mode {
			case "reset":
				req = reset
			case "rollback":
				req = rollback
			}
			before, disk, tag := digest(e.db), callSnapshot(t, e), e.revisionPulse.tag
			impact := previewImpact(t, e, req, 1)
			if impact != previewImpact(t, e, req, 1) || before != digest(e.db) || tag != e.revisionPulse.tag ||
				!bytes.Equal(disk, callSnapshot(t, e)) || e.revision() != req.Revision {
				t.Fatal("preview was unstable or mutated state")
			}
			rejectImpact(t, e, req, "")
			rejectImpact(t, e, req, "bad")
			rejectImpact(t, e, req, previewImpact(t, e, policyPatch(t, e, `{"workers":4}`), 1).ReviewGuard)
			// Reset and rollback resolve to the same candidate, but are
			// different operations and must not be interchangeable.
			rejectImpact(t, e, rollback, previewImpact(t, e, reset, 1).ReviewGuard)
			req.ReviewGuard = impact.ReviewGuard
			version, paid := e.db.Settings.Version, e.db.Spent
			got, err := e.ApplySettings(req)
			if err != nil || got != impact || e.db.Settings.Version != version+1 || e.revision() == req.Revision {
				t.Fatalf("apply: %+v %v", got, err)
			}
			if mode == "save" && e.cfg.Workers != 3 || mode != "save" && digest(e.cfg) != digest(e.defaults) {
				t.Fatal("wrong effective settings")
			}
			message := e.db.Settings.Changes[0].Message
			if message != e.db.Settings.History[0].Message || e.db.Settings.History[0].ID != req.Revision ||
				!strings.Contains(message, "撤销 1") || strings.Contains(message, task.ID) || strings.Contains(message, task.Repo) {
				t.Fatal("missing or unsafe settings audit text")
			}
			log := task.Logs[len(task.Logs)-1].Message
			if !strings.Contains(log, fmt.Sprintf("设置版本 %d", version+1)) || !strings.Contains(log, "撤销") ||
				task.Status != "failed" || task.ReviewSource != 0 || digest(e.db.ReviewCandidates[task.ID]) != original {
				t.Fatal("authorization not retired with original patch")
			}
			raw := callSnapshot(t, e)
			if bytes.Contains(raw, []byte(impact.ReviewGuard)) || bytes.Contains(raw, []byte(`"review_guard"`)) {
				t.Fatal("transient confirmation persisted")
			}
			x, _ := bootCallSnapshot(t, e, raw)
			q := reviewQuote(t, x)
			if q.Queued || q.Revision == "" || x.step(t.Context()) || e.step(t.Context()) || x.db.Spent != paid ||
				digest(x.db.ReviewCandidates[task.ID]) != original || len(m.calls) != 4 || m.tests != 1 || len(repo.publications) != 0 {
				t.Fatal("lost draft, reused approval or charged for revocation")
			}
		})
	}
}

func TestSettingsImpactQueueChanges(t *testing.T) {
	e, _, _ := failedReview(t)
	first := e.db.Tasks[0]
	req := policyPatch(t, e, `{"workers":3}`)
	zero := previewImpact(t, e, req, 0)
	if err := e.Create(first.Repo, "second task", "another review"); err != nil || !e.step(t.Context()) {
		t.Fatal("second dispatch", err)
	}
	second := e.db.Tasks[0]
	if second == first || second.Status != "failed" || zero != previewImpact(t, e, req, 0) {
		t.Fatal("unconfirmed drafts affected guard")
	}
	enqueueReview(t, e)
	rejectImpact(t, e, req, zero.ReviewGuard)
	one := previewImpact(t, e, req, 1)
	if err := e.Action(second.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	rejectImpact(t, e, req, one.ReviewGuard)
	paused := previewImpact(t, e, req, 1)
	q := e.reviewQuoteLocked(AdminEntry(), first)
	if q == nil || e.RetryReview(AdminEntry(), first.ID, ReviewRetryInput{q.Revision, true}) != nil {
		t.Fatal("authorize first task")
	}
	two := previewImpact(t, e, req, 2)
	slices.Reverse(e.db.Tasks)
	if two != previewImpact(t, e, req, 2) {
		t.Fatal("guard depended on storage order")
	}
	if err := e.Action(second.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	previewImpact(t, e, req, 1)
	rejectImpact(t, e, req, paused.ReviewGuard) // same count, different grant
	sub, job := callJob(t, e)
	if job.reviewDraft == nil || previewImpact(t, e, req, 0) != zero {
		t.Fatal("claimed review still counted")
	}
	rejectImpact(t, e, req, one.ReviewGuard)
	if got, err := e.ApplySettings(req); err != nil || got != zero {
		t.Fatal("legacy save with no grants", err)
	}
	e.work(t.Context(), sub, job)
	callSnapshot(t, e)
}

func TestSettingsImpactFreshConsentAfterCooldown(t *testing.T) {
	e, repo, _ := failedReview(t)
	e.forge = &limitedReviewRepo{reviewRepo: repo, fail: true}
	enqueueReview(t, e)
	req := policyPatch(t, e, `{"workers":3}`)
	before := previewImpact(t, e, req, 1)
	candidates := digest(e.db.ReviewCandidates)
	if !e.step(t.Context()) {
		t.Fatal("missing preflight")
	}
	e.forge = repo
	enqueueReview(t, e)
	if candidates != digest(e.db.ReviewCandidates) {
		t.Fatal("expected the same patch, attempt and settings")
	}
	rejectImpact(t, e, req, before.ReviewGuard)
}

func TestSettingsImpactNoOpAndInvalid(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	before, tag := digest(e.db), e.revisionPulse.tag
	req := policyPatch(t, e, reviewPolicy)
	impact := previewImpact(t, e, req, 0)
	rejectImpact(t, e, req, strings.Repeat("0", 64))
	if got, err := e.ApplySettings(req); err != nil || got != impact {
		t.Fatal("no-op save", err)
	}
	for _, bad := range []SettingsPatch{
		{Revision: "stale", Reset: true},
		{Revision: req.Revision, Rollback: "unknown"},
		{Revision: req.Revision, Reset: true, Values: req.Values},
		policyPatch(t, e, `{"workers":0}`),
		policyPatch(t, e, `{"data":"private"}`),
		policyPatch(t, e, `{"model":"review-test-secret"}`),
	} {
		_, previewErr := e.PreviewSettingsImpact(bad)
		_, saveErr := e.ApplySettings(bad)
		if previewErr == nil || saveErr == nil || previewErr.Error() != saveErr.Error() ||
			errors.Is(saveErr, ErrSettingsImpactChanged) || strings.Contains(saveErr.Error(), "review-test-secret") {
			t.Fatal("invalid request did not fail validation consistently")
		}
	}
	if digest(e.db) != before || tag != e.revisionPulse.tag || !reviewQuote(t, e).Queued {
		t.Fatal("no-op or invalid request changed a grant")
	}
}

func TestSettingsImpactWriteFailure(t *testing.T) {
	e, _, _ := failedReview(t)
	enqueueReview(t, e)
	if err := e.Action(e.db.Tasks[0].ID, "pause"); err != nil {
		t.Fatal(err)
	}
	req := policyPatch(t, e, `{"scan_minutes":30}`)
	req.ReviewGuard = previewImpact(t, e, req, 1).ReviewGuard
	before := e.db
	before.Paused = true // expected storage fault freeze
	want, wake := digest(before), e.changed
	e.path = filepath.Join(t.TempDir(), "absent", "live.json")
	if got, err := e.ApplySettings(req); err == nil || got != (SettingsImpact{}) || e.fault == nil || e.changed != wake ||
		digest(e.db) != want || e.revision() != req.Revision {
		t.Fatal("failed write changed settings, timers, task or authorization", err)
	}
}
