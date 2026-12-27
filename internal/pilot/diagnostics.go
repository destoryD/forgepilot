package pilot

import (
	"context"
	"errors"
	"slices"
	"time"

	"forgepilot/internal/agent"
)

type Check struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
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
	if ai, ok := e.models.(*agent.Client); ok {
		client := *ai
		client.Model, client.ReviewModel = cfg.Model, cfg.Reviewer
		sub, stop := context.WithTimeout(ctx, 8*time.Second)
		listed, err := client.ProbeModels(sub)
		stop()
		if err != nil {
			add("模型服务", "error", "无法读取模型目录，请检查网络、服务地址和密钥")
		} else if !listed {
			add("模型服务", "warn", "服务未提供可用目录或找不到指定模型，请核对模型名")
		} else {
			add("模型服务", "ok", "模型目录包含编码和审查所需模型")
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
		if !ok || ctx.Err() != nil {
			add(r.Name, "warn", "未完成分支可读性检查")
			continue
		}
		sub, stop := context.WithTimeout(ctx, 6*time.Second)
		err := gh.CheckBranch(sub, r.Name, r.Base)
		stop()
		if err != nil {
			add(r.Name, "error", "无法读取基准分支，请检查 GitHub 权限、网络和分支名称")
		} else {
			add(r.Name, "ok", "可读取分支 "+r.Base+"，未验证写入权限")
		}
	}
	return result, nil
}
