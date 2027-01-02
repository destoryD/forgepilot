package pilot

import (
	"strings"
	"unicode"
)

// Only the administrator's queue detail or review quote can show this projection.
// Do not embed a profile or the editor's draft: both contain operator text.
type dispatchPlan struct {
	workflowAttempt
	ContextLimitStage string `json:"context_limit_stage,omitempty"`
	Repair            bool   `json:"repair"`
	ReviewOnly        bool   `json:"review_only"`
	Approval          string `json:"approval"`
	TestTimeout       int    `json:"test_timeout_seconds"`
}

// A failed task has no queued dispatch. Preview the exact review-only
// selection used to price the quote, without creating a grant or a hold.
func (e *Engine) reviewQuotePlan(t *Task, q *ReviewRetryQuote, choice TaskEstimate) *dispatchPlan {
	if q.Queued || q.Revision == "" || q.BlockedReason != "" || choice.Blocked || e.active[t.ID] != nil || t.Status != "failed" {
		return nil
	}
	cfg, err := e.cfg.withModelRoute(choice.Route).withRepoPolicy(e.cfg.effectivePolicy(t.Repo))
	if err != nil {
		return nil
	}
	next := *t
	next.ReviewSource = sourceAttempt(q.SourceAttempt)
	return e.dispatchPlan(cfg, &next, choice)
}

func (e *Engine) dispatchPlan(cfg Config, t *Task, choice TaskEstimate) *dispatchPlan {
	repair, reviewOnly := t.Feedback != "", t.ReviewSource != 0
	attempt, err := previewStages(cfg, t.Repo, t.Source, repair, reviewOnly, choice)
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
