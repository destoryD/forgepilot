package pilot

import (
	"strings"
	"unicode"
)

// Only the administrator's queued task detail can show this projection.
// Do not embed a profile or the editor's draft: both contain operator text.
type dispatchPlan struct {
	workflowAttempt
	ContextLimitStage string `json:"context_limit_stage,omitempty"`
	Repair            bool   `json:"repair"`
	ReviewOnly        bool   `json:"review_only"`
	Approval          string `json:"approval"`
	TestTimeout       int    `json:"test_timeout_seconds"`
}

func (e *Engine) dispatchPlan(cfg Config, t *Task, choice TaskEstimate) *dispatchPlan {
	repair, reviewOnly := t.Feedback != "", t.ReviewSource != 0
	attempt, err := previewStages(cfg, repair, reviewOnly, choice)
	if err != nil {
		return nil
	}
	// Suppress an ambiguous plan instead of showing indistinguishable
	// redacted names or publishing a URL masquerading as a model ID.
	repo, ok := cfg.repo(t.Repo)
	if !ok {
		return nil
	}
	for _, wave := range attempt.Waves {
		for _, item := range wave.Roles {
			if !e.safeDispatchLabel(repo, item.Name) {
				return nil
			}
			for r := &item; r != nil; r = r.Fallback {
				if !e.safeDispatchLabel(repo, r.Model) || !e.safeDispatchLabel(repo, r.Provider) {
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
		ContextLimitStage: contextLimitStage(cfg, repo, t),
		Approval:          approval, TestTimeout: cfg.Workflow.effective().TestTimeout,
	}
}

func (e *Engine) safeDispatchLabel(repo Repo, label string) bool {
	return label != privateText && strings.IndexFunc(label, visiblePlanRune) >= 0 &&
		!attemptSensitive.MatchString(label) && !namesExcludedPath(repo, label) && e.providerLabel(label) != hiddenProviderLabel
}

func visiblePlanRune(r rune) bool {
	return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r)
}
