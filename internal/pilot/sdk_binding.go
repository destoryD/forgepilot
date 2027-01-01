package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"forgepilot/internal/agent"
)

var errSDKCatalog = errors.New("无法核对云端 Agent 固定绑定，请检查服务商目录、权限与连接")
var errSDKLimit = errors.New("云端 Agent 输出超过网关上限")

func checkSDKOutputLimit(r role, catalog agent.CatalogResult) error {
	limit := catalog.OutputLimits[r.profile.Model]
	if requested := r.profile.TaskOutputLimit(r.stage); limit > 0 && requested > limit {
		return fmt.Errorf("%s: %w（请求 %d，最多 %d Token），请调整角色输出上限或切换别名", r.name, errSDKLimit, requested, limit)
	}
	return nil
}

// Before buying any work, check the active primary roles in the frozen
// route, including later reviewers. One catalog per provider, one deadline
// for the whole check, no task inputs. Standby targets are resolved only
// on failover. The gateway must still check each actual POST atomically.
func (e *Engine) checkSDKBindings(ctx context.Context, t Task, path route) error {
	cfg := *t.dispatch
	if cfg.Mode != "live" {
		return nil
	}
	waves, _, err := remainingWaves(t, path, t.reviewDraft != nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	checked := make(map[string]agent.CatalogResult)
	var plain []role
	for _, wave := range waves {
		for _, r := range wave {
			p := r.profile
			if cfg.protocol(p.Provider) != agent.ProtocolAgentSDK {
				continue
			}
			if !agent.BoundSDKAlias(p.Model) {
				plain = append(plain, r)
				continue
			}
			catalog, ok := checked[p.Provider]
			if !ok {
				client, err := e.clientFor(cfg, p)
				adapter, supported := client.(*agent.Client)
				if err != nil || !supported || adapter == nil {
					return errSDKCatalog
				}
				catalog, err = adapter.InspectCatalog(ctx)
				if err != nil || !catalog.Supported {
					return fmt.Errorf("%s: %w", r.name, errSDKCatalog)
				}
				checked[p.Provider] = catalog
			}
			if !slices.Contains(catalog.IDs, p.Model) {
				if catalog.Limited {
					return fmt.Errorf("%s: %w", r.name, errSDKCatalog)
				}
				return fmt.Errorf("%s: %w", r.name, agent.ErrSDKBindingMismatch)
			}
			if err := checkSDKOutputLimit(r, catalog); err != nil {
				return err
			}
		}
	}
	// A pinned reviewer may supply the catalog for an earlier plain writer.
	// Reuse only explicit limits from this provider and this dispatch. Plain
	// aliases do not require a catalog or membership in a partial result.
	for _, r := range plain {
		if err := checkSDKOutputLimit(r, checked[r.profile.Provider]); err != nil {
			return err
		}
	}
	return nil
}
