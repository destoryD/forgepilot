package pilot

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// SoftwareVersion identifies both offline executables and the dashboard.
const SoftwareVersion = "1.108.0"

// Only policy values can be overridden. Endpoints, commands, credentials,
// repository scopes and listener settings remain under deployment control.
var editable = map[string]string{
	"model_concurrency": "单模型并发", "workers": "并发数", "daily_tasks": "每日任务", "daily_prs": "每日 PR",
	"max_retries": "重试次数", "timeout_minutes": "任务超时", "scan_minutes": "扫描间隔",
	"poll_minutes": "轮询间隔", "issue_label": "Issue 标签", "scanners": "扫描器",
	"max_files": "文件限制", "max_lines": "行数限制", "daily_usd": "每日预算",
	"require_approval": "发布审批", "disabled_repos": "仓库开关",
	"agents": "Agent 角色与模型", "workflow": "工作流细节", "model_routes": "模型路由",
	"prompt_templates": "提示词模板",
	"repo_policies":    "仓库策略",
}
var liveEditable = map[string]string{
	"model": "编码模型", "review_model": "审查模型", "input_per_million_usd": "输入单价", "output_per_million_usd": "输出单价",
}

type fields map[string]json.RawMessage
type VersionInfo struct {
	ID      string    `json:"id"`
	Version uint64    `json:"version"`
	Saved   time.Time `json:"saved"`
	Message string    `json:"message"`
}
type settingsVersion struct {
	VersionInfo
	Values fields `json:"values"`
}
type preferences struct {
	History []settingsVersion `json:"history,omitempty"`
	Base    string            `json:"base"`
	Values  fields            `json:"values"`
	Version uint64            `json:"version"`
	Changes []Event           `json:"changes"`
}
type SettingsPatch struct {
	ConfirmRoleScopes bool   `json:"confirm_role_scopes,omitempty"`
	ReviewGuard       string `json:"review_guard,omitempty"`
	Rollback          string `json:"rollback,omitempty"`
	Revision          string `json:"revision"`
	Values            fields `json:"values"`
	Reset             bool   `json:"reset"`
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
	Versions  []VersionInfo `json:"versions"`
	Config    Config        `json:"config"`
	Defaults  Config        `json:"defaults"`
	Revision  string        `json:"revision"`
	Changes   []Event       `json:"changes"`
	Runtime   RuntimeInfo   `json:"runtime"`
	Overrides []string      `json:"overrides"`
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
	return versionID(e.db.Settings.Version, e.cfg)
}
func versionID(version uint64, cfg Config) string {
	cfg.Listen, cfg.Data = "", ""
	return digest([]any{version, cfg})
}

var errSettingsVersionLimit = errors.New("设置版本号已达上限，无法写入新版本，请核对数据卷")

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
	return applyOverlay(base, patch, Config.Validate)
}

func applyOverlay(base Config, patch fields, validate func(Config) error) (Config, error) {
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
	if _, ok := patch["prompt_templates"]; ok {
		out.PromptTemplates = nil
	}
	if _, ok := patch["model_routes"]; ok {
		out.ModelRoutes = nil
	}
	if _, ok := patch["repo_policies"]; ok {
		out.RepoPolicies = nil
	}
	if _, ok := patch["workflow"]; ok {
		out.Workflow = nil
	}
	if len(patch) != 0 {
		b, err := json.Marshal(patch)
		if err != nil {
			return base, err
		}
		if err = json.Unmarshal(b, &out); errors.Is(err, errConfigObject) {
			return base, errors.New("请核对预算、单价、模型与路由条件，避免空值、重复字段或错误的大小写")
		} else if err != nil {
			return base, errors.New("设置类型不正确，请检查数值和选项")
		}
	}
	if err := validate(out); err != nil {
		return Config{}, err
	}
	return out, nil
}
func (c Config) settingsBase() string {
	c.Listen, c.Data = "", "" // moving the volume does not change its policy
	return digest(c)
}

// SettingsBaseChanged reports whether restoring a saved deployment base would
// discard its overrides. Unknown or malformed fingerprints are inconclusive.
func (c Config) SettingsBaseChanged(previous string) (bool, error) {
	if !accessDigest.MatchString(previous) {
		return false, errors.New("invalid settings base")
	}
	return previous != c.settingsBase(), nil
}

func (e *Engine) restoreSettings() error {
	hash := e.defaults.settingsBase()
	p := e.db.Settings
	if p == nil {
		p = &preferences{Base: hash}
		e.db.Settings = p
	}
	if p.Base != hash {
		if len(p.Values) > 0 && p.Version == math.MaxUint64 {
			return errSettingsVersionLimit
		}
		p.Base = hash
		p.History = nil // Old overrides must never be replayed onto a different deployment.
		if len(p.Values) > 0 {
			p.Values = nil
			e.db.Paused = true
			p.record("部署配置已变更，已清除旧的在线覆盖并暂停调度，请核对设置后恢复")
		}
	}
	cfg, err := applyOverlay(e.defaults, p.Values, e.ValidateConfig)
	if err != nil {
		return fmt.Errorf("读取在线设置失败: %w", err)
	}
	e.cfg = cfg
	return nil
}

func (e *Engine) Settings(auth bool) SettingsView {
	e.mu.Lock()
	defer e.mu.Unlock()
	info := RuntimeInfo{Ready: e.readyLocked(), Fault: e.fault != nil, Auth: auth, Started: e.started, Version: SoftwareVersion, Runner: "本地演示", GitHub: "离线演示"}
	if e.cfg.Mode == "live" {
		info.Runner = "本机 Docker"
		if e.runnerProbe != nil && !e.localProbe {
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
	versions := make([]VersionInfo, 0, len(p.History))
	for _, v := range p.History {
		versions = append(versions, v.VersionInfo)
	}
	return SettingsView{versions, e.cfg, e.defaults, e.revision(), p.Changes, info, slices.Sorted(maps.Keys(p.Values))}
}

func configFields(c Config) fields {
	// Both nil and [] enable every repository. Compare clears as arrays
	// without changing the original config used for deployment and version IDs.
	if c.Disabled == nil {
		c.Disabled = []string{}
	}
	b, _ := json.Marshal(c)
	var f fields
	_ = json.Unmarshal(b, &f)
	// Config omits zero for old deployment digests. Patches must preserve
	// an explicit zero when removing a nonzero deployment limit.
	if c.ModelConcurrency == 0 {
		f["model_concurrency"] = json.RawMessage("0")
	}
	if len(c.ModelRoutes) == 0 {
		// Persist explicitly clearing a non-empty deployment rule list.
		f["model_routes"] = json.RawMessage("[]")
	}
	if len(c.PromptTemplates) == 0 {
		f["prompt_templates"] = json.RawMessage("[]")
	}
	if len(c.RepoPolicies) == 0 {
		f["repo_policies"] = json.RawMessage("[]")
	}
	return f
}
func (e *Engine) rollbackTarget(id string) (Config, uint64, error) {
	for _, v := range e.db.Settings.History {
		if v.ID != id {
			continue
		}
		c, err := applyOverlay(e.defaults, v.Values, e.ValidateConfig)
		if errors.Is(err, ErrConfigCredential) {
			return Config{}, 0, ErrConfigCredential
		}
		if err != nil || versionID(v.Version, c) != id {
			return Config{}, 0, errors.New("历史配置与当前部署不兼容")
		}
		return c, v.Version, nil
	}
	return Config{}, 0, errors.New("配置版本不存在或已过期")
}

type VersionPreview struct {
	Revision string `json:"revision"`
	Changes  fields `json:"changes"`
}

// Preview contains only changed policy fields. The client confirms by ID,
// never by sending a possibly stale replacement configuration.
func (e *Engine) PreviewVersion(id string) (VersionPreview, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, _, err := e.rollbackTarget(id)
	if err != nil {
		return VersionPreview{}, err
	}
	return VersionPreview{e.revision(), changedPolicyFields(configFields(e.cfg), configFields(c), e.cfg.Mode == "live")}, nil
}

// Compare the same normalized policy values for rollback previews and the
// read-only history. A key omitted in the target can be a real change.
func changedPolicyFields(before, after fields, live bool) fields {
	keys := maps.Clone(before)
	maps.Copy(keys, after)
	diff := fields{}
	for key := range keys {
		if fieldName(key, live) != "" && !bytes.Equal(before[key], after[key]) {
			diff[key] = after[key]
		}
	}
	return diff
}

// SettingsImpact describes the settings revision that was checked, before
// any write. Do not expose the identities or contents of saved proposals.
type SettingsImpact struct {
	RoleScopeChanges int    `json:"role_scope_changes,omitempty"`
	Revision         string `json:"revision"`
	QueuedReviews    int    `json:"queued_reviews"`
	ReviewGuard      string `json:"review_guard"`
}

var ErrSettingsImpactChanged = errors.New("排队中的单次重审或设置内容已变化，请重新核对后再保存")

// Older editors can fetch the current revision after a server upgrade yet
// drop fields they don't recognize when rebuilding the whole team. Require
// explicit confirmation before losing an existing restriction. A renamed
// or removed role has no stable identifier to associate with its successor.
func changedRoleScopes(before, after AgentTeam) int {
	changes := 0
	for _, old := range before.Specialists {
		if old.Repositories == nil {
			continue
		}
		same := slices.ContainsFunc(after.Specialists, func(next Specialist) bool {
			return next.Name == old.Name && len(next.Repositories) == len(old.Repositories) &&
				coversSelection(old.Repositories, next.Repositories)
		})
		if !same {
			changes++
		}
	}
	return changes
}

type settingsChange struct {
	candidate Config
	values    fields
	message   string
	reviews   []*Task
	impact    SettingsImpact
}

// The preview and write paths share validation, normalization and the
// exact list of grants affected. A change is valid only while holding e.mu.
func (e *Engine) prepareSettingsLocked(req SettingsPatch) (settingsChange, error) {
	if e.fault != nil {
		return settingsChange{}, errors.New("请先修复数据存储")
	}
	if req.Revision != e.revision() {
		return settingsChange{}, errors.New("设置已被其他操作更新，请重新加载后修改")
	}
	if req.Rollback != "" {
		if req.Reset || len(req.Values) != 0 {
			return settingsChange{}, errors.New("回滚不能同时提交其他修改")
		}
	} else if req.Reset == (len(req.Values) > 0) {
		return settingsChange{}, errors.New("请提交修改或选择恢复默认值")
	}
	candidate := e.defaults
	prefix := "更新了"
	if req.Rollback != "" {
		cfg, version, err := e.rollbackTarget(req.Rollback)
		if err != nil {
			return settingsChange{}, err
		}
		candidate = cfg
		prefix = fmt.Sprintf("回滚到版本 %d · ", version)
	} else if !req.Reset {
		cfg, err := applyOverlay(e.cfg, req.Values, e.ValidateConfig)
		if err != nil {
			return settingsChange{}, err
		}
		candidate = cfg
	} else if err := e.ValidateConfig(candidate); err != nil {
		return settingsChange{}, err
	}
	// Older deployments may contain a comma even though GitHub scanning
	// requires one label. Keep the volume readable so it can be corrected.
	if candidate.Mode == "live" && candidate.Label != e.cfg.Label && strings.Contains(candidate.Label, ",") {
		return settingsChange{}, errors.New("请填写单个 Issue 标签，不支持英文逗号")
	}
	// A redundant empty list will not be saved as an override. Match the
	// representation restored from the deployment so the revision survives restart.
	if len(candidate.Disabled) == 0 && len(e.defaults.Disabled) == 0 {
		candidate.Disabled = slices.Clone(e.defaults.Disabled)
	}
	old, base, next := configFields(e.cfg), configFields(e.defaults), configFields(candidate)
	change := settingsChange{candidate: candidate, values: fields{}}
	var changed []string
	keys := maps.Clone(old)
	maps.Copy(keys, next)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if next[k] != nil && !bytes.Equal(next[k], base[k]) {
			change.values[k] = next[k]
		}
		if !bytes.Equal(old[k], next[k]) {
			changed = append(changed, fieldName(k, candidate.Mode == "live"))
		}
	}
	if len(changed) > 0 {
		if e.db.Settings.Version == math.MaxUint64 {
			return settingsChange{}, errSettingsVersionLimit
		}
		if req.Reset {
			prefix = "恢复部署默认值 · "
		}
		change.message = prefix + strings.Join(changed, "、")
		change.reviews = e.queuedReviewGrants()
		if n := len(change.reviews); n != 0 {
			change.message += fmt.Sprintf(" · 已撤销 %d 项排队中的单次重审授权", n)
		}
	}
	change.impact = SettingsImpact{
		RoleScopeChanges: changedRoleScopes(e.cfg.team(), candidate.team()),
		Revision:         req.Revision, QueuedReviews: len(change.reviews),
		ReviewGuard: e.settingsReviewGuard(req, candidate, change.reviews),
	}
	return change, nil
}

func (e *Engine) PreviewSettingsImpact(req SettingsPatch) (SettingsImpact, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change, err := e.prepareSettingsLocked(req)
	return change.impact, err
}

// UpdateSettings preserves the trusted in-process interface. HTTP callers
// must use ApplySettings to confirm review grants and role scope changes.
func (e *Engine) UpdateSettings(req SettingsPatch) error {
	_, err := e.applySettings(req, false)
	return err
}

func (e *Engine) ApplySettings(req SettingsPatch) (SettingsImpact, error) {
	return e.applySettings(req, true)
}

func (e *Engine) applySettings(req SettingsPatch, requireGuard bool) (SettingsImpact, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change, err := e.prepareSettingsLocked(req)
	if err != nil {
		return SettingsImpact{}, err
	}
	impact := change.impact
	if requireGuard && impact.RoleScopeChanges > 0 && (!req.ConfirmRoleScopes || req.ReviewGuard == "") {
		return SettingsImpact{}, errors.New("已有子 Agent 的仓库范围将改变，请刷新页面并明确确认范围调整后再保存")
	}
	if (req.ReviewGuard != "" || requireGuard && impact.QueuedReviews > 0) && req.ReviewGuard != impact.ReviewGuard {
		return SettingsImpact{}, ErrSettingsImpactChanged
	}
	if change.message == "" {
		return impact, nil
	}
	prev := e.db.Settings
	p := *prev
	p.Values = change.values
	previous := settingsVersion{VersionInfo{impact.Revision, p.Version, now(), change.message}, prev.Values}
	p.History = append([]settingsVersion{previous}, p.History[:min(19, len(p.History))]...)
	p.record(change.message)
	e.db.Settings = &p
	undoReview := e.revokeQueuedReviews(change.reviews, p.Version)
	if err := e.save(); err != nil {
		undoReview()
		e.db.Settings = prev
		return SettingsImpact{}, errors.New("设置写入失败，调度已暂停")
	}
	candidate := change.candidate
	if e.cfg.ScanEvery != candidate.ScanEvery || e.cfg.PollEvery != candidate.PollEvery {
		close(e.changed)
		e.changed = make(chan struct{})
	}
	e.cfg = candidate
	return impact, nil
}
