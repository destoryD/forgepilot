package pilot

import (
	"strings"
	"unicode"
)

// Only the administrator's queued task detail can show this projection.
// Do not embed a profile or the editor's draft: both contain operator text.
type dispatchPlan struct {
	workflowAttempt
	Repair      bool   `json:"repair"`
	ReviewOnly  bool   `json:"review_only"`
	Approval    string `json:"approval"`
	TestTimeout int    `json:"test_timeout_seconds"`
}

func (e *Engine) dispatchPlan(cfg Config, t *Task, choice TaskEstimate) *dispatchPlan {
	repair, reviewOnly := t.Feedback != "", t.ReviewSource != 0
	attempt, err := previewStages(cfg, repair, reviewOnly, choice)
	if err != nil {
		return nil
	}
	// Suppress an ambiguous plan instead of showing indistinguishable
	// redacted names or publishing a URL masquerading as a model ID.
	valid := func(label string) bool {
		return strings.IndexFunc(label, visiblePlanRune) >= 0 && !attemptSensitive.MatchString(label) &&
			!strings.Contains(label, "://") && !e.containsModelCredential(label)
	}
	for _, wave := range attempt.Waves {
		for _, item := range wave.Roles {
			if !valid(item.Name) {
				return nil
			}
			for r := &item; r != nil; r = r.Fallback {
				if !valid(r.Model) || !valid(r.Provider) {
					return nil
				}
			}
		}
	}
	// A later policy change, quota or path overlap can still require review.
	approval := "conditional"
	if reviewOnly || cfg.Approval {
		approval = "required"
	}
	return &dispatchPlan{
		workflowAttempt: attempt, Repair: repair, ReviewOnly: reviewOnly,
		Approval: approval, TestTimeout: cfg.Workflow.effective().TestTimeout,
	}
}

func visiblePlanRune(r rune) bool {
	return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r)
}
