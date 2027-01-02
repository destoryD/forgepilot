package pilot

import (
	"encoding/json"
	"errors"

	"forgepilot/internal/agent"
)

// Validate even inactive roles in stored overrides and historical revisions.
// Do not require the old provider or repository to still exist.
func checkStoredRoles(raw json.RawMessage, schema int) error {
	var team AgentTeam
	if json.Unmarshal(raw, &team) != nil {
		return errors.New("存储的 Agent 参数无效")
	}
	profiles := []agent.Profile{team.Main, team.Reviewer, team.Repair.Profile, team.Planner.Profile}
	hasSources := false
	for _, s := range team.Specialists {
		hasSources = hasSources || s.Sources != nil || s.AdviceFrom != nil || s.Repositories != nil
		profiles = append(profiles, s.Profile)
	}
	if hasSources && (schema < 10 || len(team.Specialists) > 6 || validateOrchestration(team) != nil) {
		return errors.New("存储的 Agent 来源或依赖无效")
	}
	for _, p := range profiles {
		if p.ValidateRetries() != nil {
			return errors.New("存储的 Agent 限流重试设置无效")
		}
	}
	return nil
}
