package pilot

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Only policy values can be overridden. Endpoints, commands, credentials,
// repository scopes and listener settings remain under deployment control.
var editable = map[string]string{
	"workers": "并发数", "daily_tasks": "每日任务", "daily_prs": "每日 PR",
	"max_retries": "重试次数", "timeout_minutes": "任务超时", "scan_minutes": "扫描间隔",
	"poll_minutes": "轮询间隔", "issue_label": "Issue 标签", "scanners": "扫描器",
	"max_files": "文件限制", "max_lines": "行数限制", "daily_usd": "每日预算",
	"require_approval": "发布审批", "disabled_repos": "仓库开关",
	"agents": "Agent 角色与模型", "workflow": "工作流细节",
}
var liveEditable = map[string]string{
	"model": "编码模型", "review_model": "审查模型", "input_per_million_usd": "输入单价", "output_per_million_usd": "输出单价",
}

type fields map[string]json.RawMessage
type preferences struct {
	Base    string  `json:"base"`
	Values  fields  `json:"values"`
	Version uint64  `json:"version"`
	Changes []Event `json:"changes"`
}
type SettingsPatch struct {
	Revision string `json:"revision"`
	Values   fields `json:"values"`
	Reset    bool   `json:"reset"`
}
type RuntimeInfo struct {
	Ready    bool      `json:"ready"`
	Fault    bool      `json:"storage_fault"`
	Runner   string    `json:"runner"`
	GitHub   string    `json:"github"`
	ModelKey bool      `json:"model_key"`
	Auth     bool      `json:"auth"`
	Started  time.Time `json:"started_at"`
	Version  string    `json:"version"`
}
type SettingsView struct {
	Config    Config      `json:"config"`
	Defaults  Config      `json:"defaults"`
	Revision  string      `json:"revision"`
	Changes   []Event     `json:"changes"`
	Runtime   RuntimeInfo `json:"runtime"`
	Overrides []string    `json:"overrides"`
}

func (e *Engine) disabled(name string) bool { return slices.Contains(e.cfg.Disabled, name) }
func (e *Engine) configuration() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}
func digest(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (e *Engine) revision() string {
	return digest([]any{e.db.Settings.Version, e.cfg})
}
func (p *preferences) record(msg string) {
	p.Version++
	p.Changes = append([]Event{{Time: now(), Message: msg}}, p.Changes[:min(99, len(p.Changes))]...)
}
func fieldName(k string, live bool) string {
	if live && liveEditable[k] != "" {
		return liveEditable[k]
	}
	return editable[k]
}
func overlay(base Config, patch fields) (Config, error) {
	for k, raw := range patch {
		if fieldName(k, base.Mode == "live") == "" {
			return base, errors.New("请求包含未知字段或需要在部署文件中修改的配置")
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return base, errors.New("设置值不能为 null")
		}
	}
	// Do not let json.Unmarshal reuse the backing store of deployed slices.
	out := base
	out.Scanners = slices.Clone(base.Scanners)
	out.Disabled = slices.Clone(base.Disabled)
	// Nested editors submit complete objects. Never mutate another attempt's
	// profile or leave removed optional fields inherited from the old object.
	if _, ok := patch["agents"]; ok {
		out.Team = nil
	}
	if _, ok := patch["workflow"]; ok {
		out.Workflow = nil
	}
	b, err := json.Marshal(patch)
	if err != nil {
		return base, err
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&out); err != nil || decoder.Decode(new(any)) != io.EOF {
		return base, errors.New("设置类型不正确，请检查数值和选项")
	}
	return out, out.Validate()
}
func (e *Engine) restoreSettings() error {
	c := e.defaults
	c.Listen, c.Data = "", "" // moving the volume does not change its policy
	hash := digest(c)
	p := e.db.Settings
	if p == nil {
		p = &preferences{Base: hash}
		e.db.Settings = p
	}
	if p.Base != hash {
		p.Base = hash
		if len(p.Values) > 0 {
			p.Values = nil
			e.db.Paused = true
			p.record("部署配置已变更，已清除旧的在线覆盖并暂停调度，请核对设置后恢复")
		}
	}
	cfg, err := overlay(e.defaults, p.Values)
	if err != nil {
		return fmt.Errorf("读取在线设置失败: %w", err)
	}
	e.cfg = cfg
	return nil
}

func (e *Engine) Settings(auth bool) SettingsView {
	e.mu.Lock()
	defer e.mu.Unlock()
	info := RuntimeInfo{Ready: e.fault == nil && !e.runnerDown, Fault: e.fault != nil, Auth: auth, Started: e.started, Version: "1.2.0", Runner: "本地演示", GitHub: "离线演示"}
	if e.cfg.Mode == "live" {
		info.Runner = "本机 Docker"
		if e.runnerProbe != nil {
			info.Runner = "独立 Docker 执行器"
		}
		info.GitHub = "GitHub App"
		if gh, ok := e.forge.(*forge.Client); ok && gh.Token != "" {
			info.GitHub = "GitHub 访问令牌"
		}
		if ai, ok := e.models.(*agent.Client); ok {
			info.ModelKey = ai.APIKey != ""
		}
	}
	p := e.db.Settings
	return SettingsView{e.cfg, e.defaults, e.revision(), p.Changes, info, slices.Sorted(maps.Keys(p.Values))}
}

func configFields(c Config) fields {
	b, _ := json.Marshal(c)
	var f fields
	_ = json.Unmarshal(b, &f)
	return f
}
func (e *Engine) UpdateSettings(req SettingsPatch) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return errors.New("请先修复数据存储")
	}
	if req.Revision != e.revision() {
		return errors.New("设置已被其他操作更新，请重新加载后修改")
	}
	if req.Reset == (len(req.Values) > 0) {
		return errors.New("请提交修改或选择恢复默认值")
	}
	candidate := e.defaults
	if !req.Reset {
		cfg, err := overlay(e.cfg, req.Values)
		if err != nil {
			return err
		}
		candidate = cfg
	}
	old, base, next := configFields(e.cfg), configFields(e.defaults), configFields(candidate)
	p := *e.db.Settings
	p.Values = fields{}
	var changed []string
	keys := maps.Clone(old)
	maps.Copy(keys, next)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if next[k] != nil && !bytes.Equal(next[k], base[k]) {
			p.Values[k] = next[k]
		}
		if !bytes.Equal(old[k], next[k]) {
			changed = append(changed, fieldName(k, candidate.Mode == "live"))
		}
	}
	if len(changed) == 0 {
		return nil
	}
	prefix := "更新了"
	if req.Reset {
		prefix = "恢复部署默认值 · "
	}
	p.record(prefix + strings.Join(changed, "、"))
	prev := e.db.Settings
	e.db.Settings = &p
	if err := e.save(); err != nil {
		e.db.Settings = prev
		return errors.New("设置写入失败，调度已暂停")
	}
	if e.cfg.ScanEvery != candidate.ScanEvery || e.cfg.PollEvery != candidate.PollEvery {
		close(e.changed)
		e.changed = make(chan struct{})
	}
	e.cfg = candidate
	return nil
}
