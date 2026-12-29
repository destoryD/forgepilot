package pilot

import (
	"errors"
	"fmt"
	"strings"

	"forgepilot/internal/agent"
)

const (
	maxPromptTemplates = 24
	promptLibraryBytes = 36 << 10
)

type PromptTemplate struct {
	ID          agent.PromptTemplateID `json:"id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Body        string                 `json:"body"`
}

func (c Config) validatePromptTemplates() error {
	if len(c.PromptTemplates) > maxPromptTemplates {
		return errors.New("提示词模板最多 24 条")
	}
	seen := make(map[agent.PromptTemplateID]bool, len(c.PromptTemplates))
	total := 0
	for i, t := range c.PromptTemplates {
		switch {
		case !t.ID.Valid() || seen[t.ID]:
			return fmt.Errorf("提示词模板 %d 的 ID 重复或无效，请以小写字母开头并仅用小写字母、数字、下划线和连字符，最多 40 个字符", i+1)
		case len(t.Name) == 0 || len(t.Name) > 80 || strings.TrimSpace(t.Name) != t.Name || !goalField(t.Name, 80, false):
			return fmt.Errorf("提示词模板 %d 的名称须为 1–80 字节单行文本，不能含首尾空白", i+1)
		case len(t.Description) > 320 || !goalField(t.Description, 320, true):
			return fmt.Errorf("提示词模板 %d 的说明须为最多 320 字节的文本", i+1)
		case len(t.Body) > 4000 || strings.TrimSpace(t.Body) == "" || !goalField(t.Body, 4000, true):
			return fmt.Errorf("提示词模板 %d 的正文须为 1–4000 字节的非空文本", i+1)
		case agent.SensitivePrompt(string(t.ID)) || agent.SensitivePrompt(t.Name) || agent.SensitivePrompt(t.Body) || agent.SensitivePrompt(t.Description):
			return fmt.Errorf("提示词模板 %d 疑似包含凭据，请先移除", i+1)
		}
		total += len(t.Body)
		if total > promptLibraryBytes {
			return errors.New("提示词模板正文总计不能超过 36 KiB")
		}
		seen[t.ID] = true
	}
	return nil
}

// Template bodies and role instructions are literal UTF-8, never executable
// templates. A single resolver is shared by validation, preview and dispatch.
// Do not modify the stored profile or copy the resolved prompt into history.
func (c Config) effectivePrompt(p agent.Profile) (string, error) {
	text := p.Prompt
	if id := p.PromptTemplate; id != "" {
		var body string
		for _, t := range c.PromptTemplates {
			if t.ID == id {
				body = t.Body
				break
			}
		}
		if body == "" {
			return "", errors.New("找不到引用的提示词模板，请先解除引用或恢复模板")
		}
		if text == "" {
			text = body
		} else {
			text = body + "\n\n" + text
		}
	}
	if len(text) > 6000 || !goalField(text, 6000, true) {
		return "", errors.New("模板与角色附加指令合计须为最多 6000 字节的文本")
	}
	if agent.SensitivePrompt(text) {
		return "", errors.New("生效附加指令疑似包含凭据，请先移除")
	}
	return text, nil
}

type PromptPreviewRequest struct {
	Repo     string `json:"repo,omitempty"`
	Revision string `json:"revision"`
	Values   fields `json:"values"`
}

type PromptPreview struct {
	Repo     string       `json:"repo,omitempty"`
	Revision string       `json:"revision"`
	Roles    []PromptRole `json:"roles"`
}

type PromptRole struct {
	RepoTemplate agent.PromptTemplateID `json:"repo_prompt_template,omitempty"`
	Name         string                 `json:"name"`
	Stage        string                 `json:"stage"`
	Enabled      bool                   `json:"enabled"`
	Template     agent.PromptTemplateID `json:"prompt_template"`
	Prompt       string                 `json:"prompt"`
	Bytes        int                    `json:"bytes"`
}

// Include disabled roles: they still own their references and must remain
// valid on reactivation. Previews never include fixed prompts or credentials.
func (c Config) promptRoles() ([]PromptRole, error) {
	team := c.team()
	roles := make([]PromptRole, 0, 4+len(team.Specialists))
	add := func(name, stage string, enabled bool, p agent.Profile) error {
		if agent.SensitivePrompt(name) {
			return errors.New("角色名称疑似包含凭据，请先移除")
		}
		prompt, err := c.effectivePrompt(p)
		if err != nil {
			return fmt.Errorf("角色 %s 的提示词无效，%w", name, err)
		}
		roles = append(roles, PromptRole{Name: name, Stage: stage, Enabled: enabled, Template: p.PromptTemplate, Prompt: prompt, Bytes: len(prompt)})
		return nil
	}
	for _, item := range []struct {
		name, stage string
		enabled     bool
		profile     agent.Profile
	}{
		{"主 Agent", "code", true, team.Main},
		{"审查", "review", true, team.Reviewer},
		{"规划", "plan", team.Planner.Enabled, team.Planner.Profile},
		{"返修", "code", team.Repair.Enabled, team.Repair.Profile},
	} {
		if err := add(item.name, item.stage, item.enabled, item.profile); err != nil {
			return nil, err
		}
	}
	for _, s := range team.Specialists {
		if err := add(s.Name, s.Stage, s.Enabled, s.Profile); err != nil {
			return nil, err
		}
	}
	return roles, nil
}

func (e *Engine) PreviewPrompts(req PromptPreviewRequest) (PromptPreview, error) {
	e.mu.Lock()
	cfg, revision := e.cfg, e.revision()
	e.mu.Unlock()
	if req.Revision != revision {
		return PromptPreview{}, errors.New("设置已被其他操作更新，请重新加载后修改")
	}
	if req.Values == nil {
		return PromptPreview{}, errors.New("缺少设置草稿，请使用空对象预览当前配置")
	}
	draft, err := applyOverlay(cfg, req.Values, e.ValidateConfig)
	if err != nil {
		return PromptPreview{}, err
	}
	var policy RepoPolicy
	if req.Repo != "" {
		if _, ok := draft.repo(req.Repo); !ok {
			return PromptPreview{}, errors.New("请选择已部署的仓库")
		}
		policy = draft.effectivePolicy(req.Repo)
		draft, err = draft.withRepoPolicy(policy)
		if err != nil {
			return PromptPreview{}, err
		}
	}
	roles, err := draft.promptRoles()
	if err != nil {
		return PromptPreview{}, err
	}
	for i := range roles {
		switch roles[i].Name {
		case "主 Agent", "返修":
			roles[i].RepoTemplate = policy.CodeTemplate
		case "审查":
			roles[i].RepoTemplate = policy.ReviewTemplate
		}
	}
	return PromptPreview{Revision: revision, Repo: req.Repo, Roles: roles}, nil
}
