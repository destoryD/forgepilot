package pilot

import (
	"errors"
	"fmt"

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

// A small context on a later reviewer must stop earlier paid calls. Do not
// include task text, role names or prompts in diagnostic messages.
func checkTaskContext(t Task, req agent.Task, patch *agent.Proposal, waves [][]role) (string, error) {
	if t.dispatch.Mode == "demo" {
		return "", nil
	}
	for _, wave := range waves {
		if len(req.Advice) > agent.MaxAdviceBytes {
			return "plan", adviceOverflow{}
		}
		for _, r := range wave {
			profile := r.profile
			prompt, err := t.dispatch.effectivePrompt(profile)
			if err != nil {
				return "", err
			}
			profile.Prompt, profile.PromptTemplate = prompt, ""
			if err := profile.CheckTaskContext(r.stage, req, patch); err != nil {
				stage := map[string]string{"plan": "规划", "code": "编码", "review": "审查"}[r.stage]
				return r.stage, fmt.Errorf("%s阶段：%w", stage, err)
			}
		}
		// Plan requires at least one nonblank byte. Only later waves must
		// fit this minimum, including JSON escaping. req is a local copy:
		// the real handoff contains only completed roles' full results.
		for _, r := range wave {
			if r.stage == "plan" {
				req.Advice += adviceLine(r.name, "x")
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
	job := Task{dispatch: &cfg, Feedback: t.Feedback}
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
