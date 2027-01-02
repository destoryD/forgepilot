package pilot

import (
	"errors"
	"fmt"
	"slices"

	"forgepilot/internal/agent"
)

// The first n waves supply advice, followed by the writer and reviewers.
// Keep preview and admission on the same frozen route and eligibility rules.
func remainingWaves(t Task, path route, reviewOnly bool) (waves [][]role, n int, err error) {
	if !reviewOnly {
		waves, err = roleWaves(t, path.before)
		if err != nil {
			return nil, 0, err
		}
		n = len(waves)
		waves = append(waves, []role{path.writer})
	}
	reviewers, err := roleWaves(t, path.after)
	if err != nil {
		return nil, 0, err
	}
	return append(waves, reviewers...), n, nil
}

// Increasing a model's context cannot raise the shared handoff limit.
type adviceOverflow struct{}

func (adviceOverflow) Error() string {
	return "规划阶段：规划建议合计不能超过 16 KiB（含角色名与换行），请减少规划角色或缩短建议"
}
func (adviceOverflow) Unwrap() error { return agent.ErrTaskContext }

type feedbackOverflow struct{}

func (feedbackOverflow) Error() string {
	return "审查与返修反馈合计超过 16 KiB（含角色名与换行），已停止自动返修，请缩短审查意见后重试"
}
func (feedbackOverflow) Unwrap() error { return agent.ErrTaskContext }

// Only the final local check, before the first reviewer is invoked, may
// return this directly. The same error from an adapter is not evidence
// that the review stopped before dispatch.
type reviewContextFailure struct{ error }

func (e reviewContextFailure) Unwrap() error { return e.error }

func (c Config) contextProfile(r role) (agent.Profile, error) {
	profile := r.profile
	prompt, err := c.effectivePrompt(profile)
	profile.Prompt, profile.PromptTemplate = prompt, ""
	return profile, err
}

// A small context on a later reviewer must stop earlier paid calls. Do not
// include task text, role names or prompts in diagnostic messages.
func checkTaskContext(t Task, req agent.Task, patch *agent.Proposal, waves [][]role) (string, error) {
	if t.dispatch.Mode == "demo" {
		return "", nil
	}
	// Project hypothetical future outputs without touching completed waves.
	var estimate adviceHandoff
	if t.advice != nil {
		estimate.parts = slices.Clip(t.advice.parts)
	}
	t.advice = &estimate
	for _, wave := range waves {
		if len(req.Advice) > agent.MaxAdviceBytes {
			return "plan", adviceOverflow{}
		}
		for _, r := range wave {
			profile, err := t.dispatch.contextProfile(r)
			if err != nil {
				return "", err
			}
			if err := profile.CheckTaskContext(r.stage, t.roleInput(r, req), patch); err != nil {
				stage := map[string]string{"plan": "规划", "code": "编码", "review": "审查"}[r.stage]
				return r.stage, fmt.Errorf("%s阶段：%w", stage, err)
			}
		}
		// Plan requires at least one nonblank byte. Only later waves must
		// fit this minimum, including JSON escaping. req is a local copy:
		// the real handoff contains only completed roles' full results.
		for _, r := range wave {
			if r.stage == "plan" {
				estimate.add(&req, r.name, adviceLine(r.name, "x"))
			}
		}
	}
	return "", nil
}

// The preview has no repository snapshot. Only flag definite overflows in
// fixed fields. The real check adds feedback, advice and the reviewed patch.
func contextLimitStage(cfg Config, repo Repo, t *Task) string {
	if cfg.Mode != "live" {
		return ""
	}
	job := Task{dispatch: &cfg, Repo: t.Repo, Source: t.Source, Feedback: t.Feedback}
	waves, _, err := remainingWaves(job, cfg.route(job.Feedback != ""), t.ReviewSource != 0)
	if err != nil {
		return ""
	}
	_, scopes := modelContext(repo, nil)
	stage, err := checkTaskContext(job, agent.Task{Title: t.Title, Description: t.Description, Allowed: scopes}, nil, waves)
	if errors.Is(err, agent.ErrTaskContext) {
		return stage
	}
	return ""
}

// Re-evaluate the selected route at quote, recovery and claim time. The
// measurement excludes system prompts so a settings change can make the
// same draft fit. Never infer changed regions from a rendered diff.
func (c Config) reviewBlock(t *Task, draft reviewCandidate, choice TaskEstimate) (reason string, contextBlocked bool) {
	if c.Mode != "live" || choice.Blocked {
		return "", false
	}
	repair := t.Feedback != ""
	if reason := c.reviewBudgetBlock(t.Repo, t.Source, repair, choice); reason != "" {
		return reason, false
	}
	const (
		tooLarge = "重审输入超过所有审查模型可用的上下文上限，请拆分任务或缩小补丁后重新生成"
		adjust   = "重审输入超出审查角色的上下文，请增大上下文上限或缩短角色指令后重新确认"
		invalid  = "无法核对重审上下文，请检查仓库策略和审查角色配置"
	)
	cfg, err := c.withModelRoute(choice.Route).withRepoPolicy(c.effectivePolicy(t.Repo))
	if err != nil {
		return invalid, true
	}
	if draft.InputBytes == 0 {
		// Older records can prove an overflow only for the fixed inputs.
		repo, ok := cfg.repo(t.Repo)
		if !ok {
			return invalid, true
		}
		if contextLimitStage(cfg, repo, t) == "review" {
			return adjust, true
		}
		return "", false
	}
	if int(draft.InputBytes) > agent.MaxReviewInputBytes {
		return tooLarge, true
	}
	waves, err := roleWaves(Task{dispatch: &cfg, Repo: t.Repo, Source: t.Source, Feedback: t.Feedback}, cfg.route(repair).after)
	if err != nil || len(waves) == 0 {
		return invalid, true
	}
	for _, wave := range waves {
		for _, r := range wave {
			profile, err := cfg.contextProfile(r)
			if err != nil {
				return invalid, true
			}
			if err := profile.CheckReviewInputBytes(int(draft.InputBytes)); errors.Is(err, agent.ErrTaskContext) {
				return adjust, true
			} else if err != nil {
				return invalid, true
			}
		}
	}
	return "", false
}
