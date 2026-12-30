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

// A small context on a later reviewer must stop earlier paid calls. Do not
// include task text, role names or prompts in diagnostic messages.
func checkTaskContext(t Task, req agent.Task, patch *agent.Proposal, waves [][]role) (string, error) {
	if t.dispatch.Mode == "demo" {
		return "", nil
	}
	for _, wave := range waves {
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
