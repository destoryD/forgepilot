package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
)

type Check struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// Clients can select only a deployed provider, never a URL supplied by HTTP.
func (e *Engine) catalogClient(provider string) (*agent.Client, error) {
	cfg := e.configuration()
	if cfg.Mode != "live" {
		return nil, errors.New("演示模式不连接模型服务")
	}
	if provider != "" && e.providerLabel(provider) == hiddenProviderLabel {
		return nil, ErrProviderUnknown
	}
	client, err := e.clientFor(cfg, agent.Profile{Provider: provider})
	if err != nil {
		return nil, err
	}
	ai, ok := client.(*agent.Client)
	if !ok {
		return nil, errors.New("适配器不支持模型目录")
	}
	return ai, nil
}

// Remove a label that contains any configured credential, including one
// belonging to a different provider. Never return a synthetic model ID.
func (e *Engine) visibleModelIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && e.providerLabel(id) != hiddenProviderLabel {
			out = append(out, id)
		}
	}
	return out
}

func (e *Engine) ModelCatalog(ctx context.Context, provider string) ([]string, error) {
	details, err := e.ModelCatalogDetails(ctx, provider)
	return details.Models, err
}

type ModelDirectory struct {
	Models       []string       `json:"models"`
	OutputLimits map[string]int `json:"output_limits,omitempty"`
}

func (e *Engine) ModelCatalogDetails(ctx context.Context, provider string) (ModelDirectory, error) {
	var out ModelDirectory
	ai, err := e.catalogClient(provider)
	if err != nil {
		return out, err
	}
	sub, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	catalog, err := ai.CatalogDetails(sub)
	if err != nil {
		return out, errors.New("无法读取模型目录，请检查网络、服务地址和密钥")
	}
	out.Models = e.visibleModelIDs(catalog.IDs)
	if len(catalog.OutputLimits) > 0 {
		out.OutputLimits = make(map[string]int)
		for _, id := range out.Models {
			if limit := catalog.OutputLimits[id]; limit > 0 {
				out.OutputLimits[id] = limit
			}
		}
	}
	return out, nil
}

func (e *Engine) Diagnose(ctx context.Context) ([]Check, error) {
	if !e.diagnosing.TryLock() {
		return nil, errors.New("正在进行连接检查")
	}
	defer e.diagnosing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	info := e.Settings(false)
	cfg := info.Config
	var result []Check
	add := func(key, status, msg string) { result = append(result, Check{key, status, msg}) }
	if info.Runtime.Fault {
		add("任务存储", "error", "写入失败，请检查磁盘和数据卷权限")
	} else {
		add("任务存储", "ok", "最近一次状态写入正常")
	}
	if !info.Runtime.Ready {
		add("执行环境", "error", "当前未就绪，请检查服务日志")
	} else {
		add("执行环境", "ok", info.Runtime.Runner+"已就绪")
	}
	if len(cfg.Disabled) == len(cfg.Repos) {
		add("仓库", "warn", "所有仓库均已停用")
	}
	if cfg.Mode == "demo" {
		add("GitHub 与模型", "warn", "演示模式只使用内置样例，不会发出外部请求")
		return result, nil
	}
	localChecks := len(result)
	cooling := func(err error) bool {
		until := githubRetryAt(err)
		if !until.After(now()) {
			return false
		}
		// Report one shared deadline, never the failed URL, account, adapter
		// error or a partial list of repositories from an interrupted pass.
		result = result[:localChecks]
		add("GitHub API", "warn", "触发限流，冷却至 "+until.UTC().Format("2006-01-02 15:04:05.999999999 UTC")+"。已停止本次连接检查。")
		return true
	}
	if cooling(e.githubLimit()) {
		return result, nil
	}
	if _, ok := e.models.(*agent.Client); ok {
		path := cfg.route(false)
		roles := append([]role{path.writer}, path.before...)
		roles = append(roles, path.after...)
		if cfg.team().Repair.Enabled {
			roles = append(roles, cfg.route(true).writer)
		}
		for _, r := range roles {
			if r.profile.Fallback != nil {
				fb := r.fallback()
				fb.name += "备用"
				roles = append(roles, fb)
			}
		}
		cacheRates := 0
		// Routed primary and reviewer profiles can introduce additional
		// providers. The inherited fallback IDs were already included above.
		for i, rule := range cfg.ModelRoutes {
			bound := cfg.withModelRoute(i + 1).route(false)
			addRoute := func(r role) {
				r.name = fmt.Sprintf("路由 %d · %s", i+1, r.name)
				roles = append(roles, r)
			}
			if rule.Main != nil {
				addRoute(bound.writer)
			}
			if rule.Reviewer != nil {
				addRoute(bound.after[0])
			}
		}
		for _, r := range roles {
			if r.profile.CacheReadPrice > 0 || r.profile.CacheWritePrice > 0 {
				cacheRates++
			}
		}
		m := e.Metrics()
		if cacheRates != 0 || m.CacheReadTokens+m.CacheWriteTokens > 0 {
			add("缓存计费", "ok", fmt.Sprintf("已启用的主备路线中，%d 条设置了缓存单价。留存实仓调用报告缓存读取 %.0f、写入 %.0f Token，均已计入输入。缺少细分或单价时按普通输入计费。目录查询不验证缓存命中。", cacheRates, m.CacheReadTokens, m.CacheWriteTokens))
		}
		seen := map[string]bool{}
		nameOf := func(id string) string {
			if id == "" {
				return "模型服务"
			}
			return "模型服务 · " + e.providerLabel(id)
		}
		reportKeys := func(id string, active bool) {
			keyID := id
			if keyID == "" {
				keyID = "default"
			}
			if pool := e.providerPools[keyID]; pool != nil {
				status, message := modelKeyReport(pool.Health())
				if !active {
					message = "当前角色未使用，本次未请求目录。" + message
				}
				add(nameOf(id)+" · 密钥", status, message)
			}
		}
		for _, r := range roles {
			id := r.profile.Provider
			if seen[id] {
				continue
			}
			seen[id] = true
			name := nameOf(id)
			ids, err := e.ModelCatalog(ctx, id)
			reportKeys(id, true)
			if err != nil {
				add(name, "error", err.Error())
				continue
			}
			var missing, names []string
			for _, other := range roles {
				if other.profile.Provider != id {
					continue
				}
				name := e.providerLabel(other.name)
				names = append(names, name)
				if !slices.Contains(ids, agent.ModelID(cfg.protocol(id), other.profile.Model)) {
					missing = append(missing, name+" ("+e.providerLabel(other.profile.Model)+")")
				}
			}
			if len(missing) > 0 {
				add(name, "warn", "服务未提供目录或未找到 "+strings.Join(missing, "、"))
			} else {
				add(name, "ok", "目录已确认 "+strings.Join(names, "、"))
			}
		}
		if !seen[""] {
			reportKeys("", false)
		}
		for _, p := range cfg.Providers {
			if !seen[p.ID] {
				reportKeys(p.ID, false)
			}
		}
	} else {
		add("模型服务", "warn", "此适配器不提供目录查询")
	}
	gh, ok := e.forge.(interface {
		CheckBranch(context.Context, string, string) error
	})
	for _, r := range cfg.Repos {
		if slices.Contains(cfg.Disabled, r.Name) {
			continue
		}
		if cooling(e.githubLimit()) {
			break
		}
		if !ok || ctx.Err() != nil {
			add(r.Name, "warn", "未完成分支可读性检查")
			continue
		}
		sub, stop := context.WithTimeout(ctx, 6*time.Second)
		err := gh.CheckBranch(sub, r.Name, r.Base)
		stop()
		if cooling(err) || cooling(e.githubLimit()) {
			break
		}
		if err != nil {
			add(r.Name, "error", "无法读取基准分支，请检查 GitHub 权限、网络和分支名称")
		} else {
			add(r.Name, "ok", "可读取分支 "+r.Base+"，未验证写入权限")
		}
	}
	return result, nil
}
