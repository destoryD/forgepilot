package pilot

import (
	"encoding/json"
	"errors"

	"forgepilot/internal/agent"
)

// Validate even inactive roles in stored overrides and historical revisions.
// Do not require the old provider or repository to still exist.
func checkStoredRetries(raw json.RawMessage) error {
	var team AgentTeam
	if json.Unmarshal(raw, &team) != nil {
		return errors.New("存储的 Agent 参数无效")
	}
	profiles := []agent.Profile{team.Main, team.Reviewer, team.Repair.Profile, team.Planner.Profile}
	for _, s := range team.Specialists {
		profiles = append(profiles, s.Profile)
	}
	for _, p := range profiles {
		if p.ValidateRetries() != nil {
			return errors.New("存储的 Agent 限流重试设置无效")
		}
	}
	return nil
}
