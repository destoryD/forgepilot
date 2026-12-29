package pilot

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"forgepilot/internal/agent"
)

// A route can only select a model on an already deployed provider and raise
// the corresponding price floor. Other profile fields are not part of this
// schema, so a rule cannot override an approval, quota or fallback.
type ModelRoute struct {
	Repo     string       `json:"repo,omitempty"`
	Source   string       `json:"source,omitempty"`
	Main     *ModelTarget `json:"main,omitempty"`
	Reviewer *ModelTarget `json:"reviewer,omitempty"`
}

type ModelTarget struct {
	Model string `json:"model"`
	// nil preserves the role provider. An explicitly empty value selects
	// the deployment's default provider, just as in a role profile.
	Provider        *string `json:"provider,omitempty"`
	InputPrice      float64 `json:"input_per_million_usd,omitempty"`
	OutputPrice     float64 `json:"output_per_million_usd,omitempty"`
	CacheReadPrice  float64 `json:"cache_read_per_million_usd,omitempty"`
	CacheWritePrice float64 `json:"cache_write_per_million_usd,omitempty"`
}

const maxModelRoutes = 32

var modelSources = []string{"manual", "goal", "issue", "ci", "todo", "fixme", "missing_doc", "duplicate", "missing_test"}

type routeCondition struct{ repo, source string }

func (m *ModelTarget) apply(p agent.Profile) agent.Profile {
	if m == nil {
		return p
	}
	p.Model = m.Model
	if m.Provider != nil {
		p.Provider = *m.Provider
	}
	if m.InputPrice != 0 {
		p.InputPrice = m.InputPrice
	}
	if m.OutputPrice != 0 {
		p.OutputPrice = m.OutputPrice
	}
	if m.CacheReadPrice != 0 {
		p.CacheReadPrice = m.CacheReadPrice
	}
	if m.CacheWritePrice != 0 {
		p.CacheWritePrice = m.CacheWritePrice
	}
	return p
}

func (m *ModelTarget) checkPrice(base agent.Profile) error {
	if strings.TrimSpace(m.Model) == "" {
		return errors.New("必须填写模型 ID")
	}
	read, write := base.CacheReadPrice, base.CacheWritePrice
	if read == 0 {
		read = base.InputPrice
	}
	if write == 0 {
		write = base.InputPrice
	}
	for _, rate := range []struct{ price, floor float64 }{
		{m.InputPrice, base.InputPrice}, {m.OutputPrice, base.OutputPrice},
		{m.CacheReadPrice, read}, {m.CacheWritePrice, write},
	} {
		if rate.price != 0 && rate.price < rate.floor {
			return errors.New("单价不能低于角色的有效单价，请提高单价或留空继承")
		}
	}
	return nil
}

// validateAgents has already checked base profiles and inheritance. Validate
// the two resolved overrides with the identical protocol and fallback checks.
func (c Config) validateModelRoutes(check func(string, agent.Profile) error) error {
	if len(c.ModelRoutes) == 0 {
		return nil
	}
	if len(c.ModelRoutes) > maxModelRoutes {
		return fmt.Errorf("最多配置 %d 条模型路由", maxModelRoutes)
	}
	seen := map[routeCondition]bool{}
	base := c.route(false)
	for i, rule := range c.ModelRoutes {
		k := routeCondition{rule.Repo, rule.Source}
		switch {
		case rule.Repo == "" && rule.Source == "":
			return fmt.Errorf("模型路由 %d 至少需要指定仓库或任务来源", i+1)
		case rule.Source != "" && !slices.Contains(modelSources, rule.Source):
			return fmt.Errorf("模型路由 %d 的任务来源无效", i+1)
		case rule.Main == nil && rule.Reviewer == nil:
			return fmt.Errorf("模型路由 %d 至少需要设置主模型或审查模型", i+1)
		case seen[k]:
			return fmt.Errorf("模型路由 %d 的条件重复", i+1)
		}
		if rule.Repo != "" {
			if _, ok := c.repo(rule.Repo); !ok {
				return fmt.Errorf("模型路由 %d 指定的仓库未部署，请核对大小写", i+1)
			}
		}
		seen[k] = true
		for _, item := range []struct {
			base   role
			target *ModelTarget
		}{
			{base.writer, rule.Main}, {base.after[0], rule.Reviewer},
		} {
			if item.target == nil {
				continue
			}
			label := fmt.Sprintf("模型路由 %d · %s", i+1, item.base.name)
			if err := item.target.checkPrice(item.base.profile); err != nil {
				return fmt.Errorf("%s %w", label, err)
			}
			if err := check(label, item.target.apply(item.base.profile)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Index zero denotes the unmodified deployment. The array is replaced
// wholesale on an online edit. Existing dispatch copies keep their selection.
func (c Config) withModelRoute(index int) Config {
	c.activeRoute = nil
	if index > 0 {
		c.activeRoute = &c.ModelRoutes[index-1]
	}
	return c
}

type taskEstimate struct {
	AttemptUSD float64 `json:"attempt_usd"`
	Route      int     `json:"route"`
}

type routeEstimate struct{ first, repair float64 }
type routeEstimates struct {
	matches map[routeCondition]int
	prices  []routeEstimate
}

// Build a small decision table once per queue scan or immutable snapshot,
// not a complete profile and cost calculation per task.
func (c Config) routeEstimates() routeEstimates {
	p := routeEstimates{matches: make(map[routeCondition]int, len(c.ModelRoutes)), prices: make([]routeEstimate, len(c.ModelRoutes)+1)}
	for i, r := range c.ModelRoutes {
		p.matches[routeCondition{r.Repo, r.Source}] = i + 1
	}
	if c.Mode == "demo" {
		return p
	}
	for i := range p.prices {
		cfg := c.withModelRoute(i)
		cost := func(repair bool) float64 {
			var total float64
			for _, r := range cfg.attemptRoles(repair) {
				total += r.estimate()
			}
			return total
		}
		p.prices[i] = routeEstimate{first: cost(false), repair: cost(true)}
	}
	return p
}

// A single winner overrides its explicitly selected roles. Narrower rules
// never inherit unspecified targets from a broader matching rule.
func (p routeEstimates) match(repo, source string) int {
	if index := p.matches[routeCondition{repo, source}]; index > 0 {
		return index
	}
	if index := p.matches[routeCondition{repo, ""}]; index > 0 {
		return index
	}
	return p.matches[routeCondition{"", source}]
}

func (p routeEstimates) forTask(t *Task, replay bool) taskEstimate {
	if replay {
		return taskEstimate{}
	}
	index := p.match(t.Repo, t.Source)
	cost := p.prices[index].first
	if t.Feedback != "" {
		cost = p.prices[index].repair
	}
	return taskEstimate{AttemptUSD: cost, Route: index}
}

func (p routeEstimates) forRepo(repo string) float64 {
	// Include the default for legacy task sources not in modelSources.
	base := p.prices[p.match(repo, "")]
	amount := max(base.first, base.repair)
	if len(p.matches) > 0 {
		for _, source := range modelSources {
			choice := p.prices[p.match(repo, source)]
			amount = max(amount, choice.first, choice.repair)
		}
	}
	return amount
}

func (p routeEstimates) maximum(repos []Repo) float64 {
	var amount float64
	for _, repo := range repos {
		amount = max(amount, p.forRepo(repo.Name))
	}
	return amount
}
