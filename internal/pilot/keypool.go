package pilot

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"forgepilot/internal/agent"
)

var modelKeySuffix = regexp.MustCompile(`^[A-Z0-9]{1,16}$`)

// Validate once during deployment validation, and again at the OS boundary
// before resolving any explicitly requested secret. A provider name may
// contain underscores, so a suffix of KEY could refer to another provider's
// primary secret (e.g. "audit" and "audit_key"). FILE is reserved too.
func (c Config) ValidateModelKeyEnvs() error {
	prefixes := map[string]string{"default": "FORGEPILOT_MODEL_KEY_"}
	for _, p := range c.Providers {
		if !p.Anonymous && providerID.MatchString(p.ID) && p.ID != "default" {
			prefixes[p.ID] = "FORGEPILOT_PROVIDER_" + strings.ToUpper(p.ID) + "_KEY_"
		}
	}
	seen := map[string]bool{}
	for id, names := range c.ModelKeyEnvs {
		prefix, ok := prefixes[id]
		if !ok || len(names) == 0 || len(names) > 3 {
			return errors.New("model_key_envs 只能为已部署且非匿名的模型服务商配置 1 至 3 个备用变量名")
		}
		for _, name := range names {
			suffix, match := strings.CutPrefix(name, prefix)
			if !match || suffix == "FILE" || suffix == "KEY" || !modelKeySuffix.MatchString(suffix) || seen[name] {
				return errors.New("备用模型密钥引用无效或重复，请填写当前服务商专属前缀和 1 至 16 位大写字母或数字后缀")
			}
			seen[name] = true
		}
	}
	return nil
}

// Called once at startup before the server and workers become accessible.
func (e *Engine) SetProviderPools(pools map[string]*agent.KeyPool) {
	e.providerPools = maps.Clone(pools)
}

func modelKeyReport(h agent.KeyHealth) (string, string) {
	status := "ok"
	parts := []string{fmt.Sprintf("共 %d 把，当前首选 #%d，启动以来切换 %d 次", h.Total, h.Preferred, h.Switches)}
	if h.Rejected > 0 {
		status = "warn"
		parts = append(parts, fmt.Sprintf("鉴权拒绝 %d 次，最近为 #%d", h.Rejected, h.LastRejected))
	}
	if h.Limited > 0 {
		status = "warn"
		parts = append(parts, fmt.Sprintf("限流 %d 次，最近为 #%d", h.Limited, h.LastLimited))
	}
	parts = append(parts, "仅统计实际请求，未逐一探测")
	return status, strings.Join(parts, "。")
}
