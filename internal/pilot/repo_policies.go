package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// These additions can only reduce limits or require human intervention.
// Empty template references keep the role's original instructions.
type RepoPolicy struct {
	Repo                string                 `json:"repo"`
	Approval            bool                   `json:"require_approval"`
	Files               int                    `json:"max_files"`
	Lines               int                    `json:"max_lines"`
	TestTimeout         int                    `json:"test_timeout_seconds"`
	ManualCI            bool                   `json:"manual_ci"`
	ManualUnexplainedCI bool                   `json:"manual_unexplained_ci,omitempty"`
	ManualReview        bool                   `json:"manual_review"`
	ManualConflict      bool                   `json:"manual_conflict"`
	CodeTemplate        agent.PromptTemplateID `json:"code_prompt_template,omitempty"`
	ReviewTemplate      agent.PromptTemplateID `json:"review_prompt_template,omitempty"`
}

type RepoPolicies []RepoPolicy

// A JSON null must never silently clear an approval gate or a patch limit.
// Key spelling and duplicate checks run on the enclosing configuration.
func (p *RepoPolicies) UnmarshalJSON(b []byte) error {
	var rows []map[string]json.RawMessage
	if json.Unmarshal(b, &rows) != nil || rows == nil || len(rows) > 256 {
		return errors.New("仓库策略必须为数组，最多 256 条")
	}
	for _, row := range rows {
		if row == nil {
			return errors.New("请填写仓库策略")
		}
		for _, v := range row {
			if bytes.Equal(v, []byte("null")) {
				return errors.New("仓库策略不允许空值")
			}
		}
	}
	var policies []RepoPolicy
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policies); err != nil {
		return errors.New("仓库策略的字段或类型有误")
	}
	*p = policies
	return nil
}

// Also applied to dormant settings history on disk. The original deployment
// and library may no longer exist, so check references only on activation.
func (rows RepoPolicies) validateShape() error {
	if len(rows) > 256 {
		return errors.New("仓库策略最多 256 条")
	}
	seen := map[string]bool{}
	for i, p := range rows {
		key := strings.ToLower(p.Repo)
		switch {
		case !forge.ValidTarget(p.Repo, "main") || seen[key]:
			return fmt.Errorf("仓库策略 %d 未指定有效仓库或存在重复", i+1)
		case p.Files < 0 || p.Files > 50 || p.Lines < 0 || p.Lines > 5000 || p.TestTimeout < 0 || p.TestTimeout > 900:
			return fmt.Errorf("仓库策略 %d 须设置为 0–50 个文件、0–5000 行、0–900 秒，0 表示继承", i+1)
		case p.CodeTemplate != "" && !p.CodeTemplate.Valid() || p.ReviewTemplate != "" && !p.ReviewTemplate.Valid():
			return fmt.Errorf("仓库策略 %d 引用的模板 ID 无效", i+1)
		}
		seen[key] = true
	}
	return nil
}

func (s *preferences) validateStoredPolicies(schema int) error {
	if s == nil {
		return nil
	}
	validate := func(f fields) error {
		if raw, ok := f["agents"]; ok {
			if err := checkStoredRoles(raw, schema); err != nil {
				return err
			}
		}
		raw, ok := f["repo_policies"]
		if !ok {
			return nil
		}
		var list RepoPolicies
		if json.Unmarshal(raw, &list) != nil || list.validateShape() != nil {
			return errors.New("存储的仓库策略无效")
		}
		return nil
	}
	if err := validate(s.Values); err != nil {
		return err
	}
	for _, v := range s.History {
		if err := validate(v.Values); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) validateRepoPolicies() error {
	if err := c.RepoPolicies.validateShape(); err != nil {
		return err
	}
	for i, p := range c.RepoPolicies {
		if _, ok := c.repo(p.Repo); !ok {
			return fmt.Errorf("仓库策略 %d 必须引用已部署的仓库，请核对大小写", i+1)
		}
		if _, err := c.withRepoPolicy(p); err != nil {
			return fmt.Errorf("仓库策略 %d 的附加指令无效，%w", i+1, err)
		}
	}
	return nil
}

func (c Config) effectivePolicy(repo string) RepoPolicy {
	p := RepoPolicy{Repo: repo}
	for _, row := range c.RepoPolicies {
		if row.Repo == repo {
			p = row
			break
		}
	}
	w := c.Workflow.effective()
	p.Approval = p.Approval || c.Approval
	p.Files = tighterCap(p.Files, c.Files)
	p.Lines = tighterCap(p.Lines, c.Lines)
	p.TestTimeout = tighterCap(p.TestTimeout, w.TestTimeout)
	p.ManualCI = p.ManualCI || w.ManualCI
	p.ManualUnexplainedCI = p.ManualUnexplainedCI || w.ManualUnexplainedCI
	p.ManualReview = p.ManualReview || w.ManualReview
	p.ManualConflict = p.ManualConflict || w.ManualConflict
	return p
}

func (p RepoPolicy) manual(state string) bool {
	w := Workflow{ManualCI: p.ManualCI, ManualReview: p.ManualReview, ManualConflict: p.ManualConflict}
	return w.manual(state)
}

// Called under the publication gate lock. A tighter policy applied during
// generation, testing or review must be checked before a new journal entry.
// An existing journal stays intact if a replay is temporarily unsafe.
func (e *Engine) verifyPublicationLimits(repo string, files, lines int, res *result) error {
	p := e.cfg.effectivePolicy(repo)
	if files > p.Files || lines > p.Lines {
		res.permanent = true
		return errors.New("当前仓库的补丁限制已收紧，已停止发布，请人工核对")
	}
	return nil
}

// Stage a private copy only. The global team returned by the workflow editor
// must never acquire a selected repository's text when saving a recipe.
func (c Config) withRepoPolicy(p RepoPolicy) (Config, error) {
	c.Approval = c.Approval || p.Approval
	c.Files = tighterCap(c.Files, p.Files)
	c.Lines = tighterCap(c.Lines, p.Lines)
	w := c.Workflow.effective()
	w.TestTimeout = tighterCap(w.TestTimeout, p.TestTimeout)
	w.ManualCI = w.ManualCI || p.ManualCI
	w.ManualUnexplainedCI = w.ManualUnexplainedCI || p.ManualUnexplainedCI
	w.ManualReview = w.ManualReview || p.ManualReview
	w.ManualConflict = w.ManualConflict || p.ManualConflict
	c.Workflow = &w
	if p.CodeTemplate == "" && p.ReviewTemplate == "" {
		return c, nil
	}
	team := c.team()
	for _, target := range []struct {
		name     string
		role     *agent.Profile
		template agent.PromptTemplateID
	}{
		{"主 Agent", &team.Main, p.CodeTemplate},
		{"返修", &team.Repair.Profile, p.CodeTemplate},
		{"审查", &team.Reviewer, p.ReviewTemplate},
	} {
		role, id := target.role, target.template
		if id == "" || id == role.PromptTemplate {
			continue
		}
		body, err := c.effectivePrompt(agent.Profile{PromptTemplate: id})
		if err != nil {
			return Config{}, fmt.Errorf("%s，%w", target.name, err)
		}
		if role.Prompt != "" {
			role.Prompt += "\n\n"
		}
		role.Prompt += body
		if _, err = c.effectivePrompt(*role); err != nil {
			return Config{}, fmt.Errorf("%s，%w", target.name, err)
		}
	}
	c.Team = &team
	return c, nil
}
