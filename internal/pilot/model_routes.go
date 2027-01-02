package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"forgepilot/internal/agent"
)

// A route can only select a model on an already deployed provider and raise
// the corresponding price floor. Other profile fields are not part of this
// schema, so a rule cannot override an approval, quota or fallback.
type ModelRoute struct {
	Repo          string       `json:"repo,omitempty"`
	Source        string       `json:"source,omitempty"`
	Complexity    string       `json:"complexity,omitempty"`
	MaxAttemptUSD float64      `json:"max_attempt_usd,omitempty"`
	Main          *ModelTarget `json:"main,omitempty"`
	Reviewer      *ModelTarget `json:"reviewer,omitempty"`
}

// A JSON null would silently erase a condition or cap in an ordinary Go
// string/float field. Also reject nonzero amounts too small for float64:
// rounding one of them to zero would mean "unlimited" instead of "blocked".
func (r *ModelRoute) UnmarshalJSON(b []byte) error {
	type rule ModelRoute
	var input struct {
		rule
		Class json.RawMessage `json:"complexity"`
		Limit json.RawMessage `json:"max_attempt_usd"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return err
	}
	if input.Class != nil && (string(input.Class) == "null" || json.Unmarshal(input.Class, &input.Complexity) != nil) {
		return errors.New("invalid model route complexity")
	}
	if input.Limit != nil {
		var valid bool
		input.MaxAttemptUSD, valid = budgetNumber(json.Number(input.Limit))
		if !valid {
			return errors.New("invalid model route max_attempt_usd")
		}
	}
	*r = ModelRoute(input.rule)
	return nil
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

var modelComplexities = []string{"simple", "standard", "complex"}

type routeCondition struct{ repo, source, complexity string }

// The title and description are untrusted. Only their stored lengths
// influence the decision, never keywords, instructions, or model output.
func taskComplexity(t *Task) string {
	if t.Feedback != "" || t.Source == "ci" || len(t.DependsOn) >= 2 {
		return "complex"
	}
	chars := utf8.RuneCountInString(t.Title) + utf8.RuneCountInString(t.Description)
	if chars >= 600 {
		return "complex"
	}
	if chars <= 80 && len(t.DependsOn) == 0 {
		return "simple"
	}
	return "standard"
}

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
		k := routeCondition{rule.Repo, rule.Source, rule.Complexity}
		switch {
		case k == (routeCondition{}):
			return fmt.Errorf("模型路由 %d 至少需要指定仓库、任务来源或复杂度", i+1)
		case rule.Source != "" && !slices.Contains(modelSources, rule.Source):
			return fmt.Errorf("模型路由 %d 的任务来源无效", i+1)
		case rule.Complexity != "" && !slices.Contains(modelComplexities, rule.Complexity):
			return fmt.Errorf("模型路由 %d 的复杂度必须为 simple、standard 或 complex", i+1)
		case rule.Source == "ci" && rule.Complexity != "" && rule.Complexity != "complex":
			return fmt.Errorf("模型路由 %d 的 CI 任务始终为复杂，请选择 complex 或留空", i+1)
		case !validCost(rule.MaxAttemptUSD) || rule.MaxAttemptUSD > 1e9:
			return fmt.Errorf("模型路由 %d 的单轮预估上限应为 0 至 10 亿美元，0 表示不额外限制", i+1)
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

// TaskEstimate describes the next dispatch. If the winning rule exceeds its
// price limit, MatchedRoute retains that rule and Route becomes zero. Blocked
// means even the base profile's AttemptUSD cannot pass the same limit.
type TaskEstimate struct {
	AttemptUSD    float64 `json:"attempt_usd"`
	Route         int     `json:"route"`
	Complexity    string  `json:"complexity,omitempty"`
	MaxAttemptUSD float64 `json:"max_attempt_usd,omitempty"`
	MatchedRoute  int     `json:"matched_route,omitempty"`
	Blocked       bool    `json:"blocked,omitempty"`
}

type routeEstimate struct{ first, repair, reviewFirst, reviewRepair, cap float64 }
type teamRates struct {
	prices, precise []routeEstimate
}

// Each bit corresponds to one of the six specialist slots. An unrestricted
// axis matches legacy values and future repositories as well.
type roleMatches struct {
	any   uint8
	named map[string]uint8
}

func (m *roleMatches) add(names []string, bit uint8) {
	if names == nil {
		m.any |= bit
	}
	for _, name := range names {
		m.named[name] |= bit
	}
}

type scopedRates struct {
	repos, sources roleMatches
	teams          map[uint8]teamRates
}

func (s *scopedRates) key(repo, source string) uint8 {
	return (s.repos.any | s.repos.named[repo]) & (s.sources.any | s.sources.named[source])
}

type routeEstimates struct {
	matches   map[routeCondition]int
	prices    []routeEstimate
	precise   []routeEstimate
	scoped    *scopedRates
	daily     float64
	repoDaily map[string]float64
}

// Build a small decision table once per queue scan or immutable snapshot,
// not a complete profile and cost calculation per task.
func (c Config) routeEstimates() routeEstimates {
	n := len(c.ModelRoutes) + 1
	p := routeEstimates{matches: make(map[routeCondition]int, n-1), prices: make([]routeEstimate, n), daily: c.Budget}
	for i, r := range c.ModelRoutes {
		p.matches[routeCondition{r.Repo, r.Source, r.Complexity}] = i + 1
		p.prices[i+1].cap = r.MaxAttemptUSD
		if r.MaxAttemptUSD > 0 && p.precise == nil {
			p.precise = make([]routeEstimate, n)
			p.repoDaily = make(map[string]float64)
			for _, repo := range c.Repos {
				if repo.DailyUSD > 0 {
					p.repoDaily[repo.Name] = repo.DailyUSD
				}
			}
		}
	}
	if c.Mode == "demo" {
		return p
	}
	// A single route can have different prices for different combinations
	// of eligible roles. Price each combination once, before sharing the
	// snapshot. Empty keys stand for unlisted repositories and sources.
	for i, s := range c.team().Specialists {
		if !s.Enabled || !s.scoped() {
			continue
		}
		if p.scoped == nil {
			p.scoped = &scopedRates{
				repos:   roleMatches{named: map[string]uint8{"": 0}},
				sources: roleMatches{named: map[string]uint8{"": 0}},
				teams:   make(map[uint8]teamRates),
			}
		}
		p.scoped.repos.add(s.Repositories, 1<<i)
		p.scoped.sources.add(s.Sources, 1<<i)
	}
	if groups := p.scoped; groups != nil {
		for repo := range groups.repos.named {
			for source := range groups.sources.named {
				key := groups.key(repo, source)
				if key == 0 || groups.teams[key].prices != nil {
					continue
				}
				groups.teams[key] = teamRates{slices.Clone(p.prices), slices.Clone(p.precise)}
			}
		}
	}
	p.price(c)
	return p
}

func (p routeEstimates) rates(repo, source string) teamRates {
	if p.scoped != nil {
		if key := p.scoped.key(repo, source); key != 0 {
			return p.scoped.teams[key]
		}
	}
	return teamRates{p.prices, p.precise}
}

type rolePrice struct {
	cost     float64
	required uint8
	review   bool
}

// Resolve each model and fallback once per route and phase. Scopes change
// which charges are included, never the corresponding model settings.
func (p routeEstimates) price(c Config) {
	base := teamRates{p.prices, p.precise}
	for i := range p.prices {
		cfg := c.withModelRoute(i)
		for _, repair := range []bool{false, true} {
			var costs [10]rolePrice
			terms := costs[:0]
			for _, r := range cfg.orderedRoles(repair) {
				var bit uint8
				if slot, s := cfg.team().specialist(r.name); s != nil {
					if !s.appliesWhen(repair) {
						continue
					}
					if s.scoped() {
						bit = 1 << slot
					}
				}
				terms = append(terms, rolePrice{r.estimate(), bit, r.stage == "review"})
			}
			base.set(i, repair, 0, terms)
			if p.scoped != nil {
				for key, rates := range p.scoped.teams {
					rates.set(i, repair, key, terms)
				}
			}
		}
	}
}

func (p teamRates) set(i int, repair bool, eligible uint8, terms []rolePrice) {
	var all, reviews [10]float64
	full, review := all[:0], reviews[:0]
	var amount, reviewAmount float64
	for _, r := range terms {
		if r.required != 0 && r.required&eligible == 0 {
			continue
		}
		amount += r.cost
		full = append(full, r.cost)
		if r.review {
			reviewAmount += r.cost
			review = append(review, r.cost)
		}
	}
	// Keep the original order for ordinary quotes and the historical
	// minimum budget. Compensated totals disambiguate cap boundaries.
	p.prices[i].set(repair, amount, reviewAmount)
	if p.precise != nil {
		p.precise[i].set(repair, sumCosts(full), sumCosts(review))
	}
}

func (r *routeEstimate) set(repair bool, full, review float64) {
	if repair {
		r.repair, r.reviewRepair = full, review
	} else {
		r.first, r.reviewFirst = full, review
	}
}

// A single winner overrides its explicitly selected roles. Narrower rules
// never inherit unspecified targets from a broader matching rule.
func (p routeEstimates) match(repo, source, complexity string) int {
	if len(p.matches) == 0 {
		return 0
	}
	for _, key := range [...]routeCondition{
		{repo, source, complexity}, {repo, source, ""},
		{repo, "", complexity}, {repo, "", ""},
		{"", source, complexity}, {"", source, ""}, {"", "", complexity},
	} {
		if index := p.matches[key]; index > 0 {
			return index
		}
	}
	return 0
}

func (p routeEstimates) forTask(t *Task, replay bool) TaskEstimate {
	if replay {
		return TaskEstimate{}
	}
	return p.selectStage(t.Repo, t.Source, taskComplexity(t), t.Feedback != "", t.ReviewSource != 0 || t.reviewDraft != nil)
}

// No route may undercut a role's deployed price floor. The unmodified team
// is therefore the least expensive candidate and never inherits a different
// rule's provider. Keep the winning cap even if using that default team.
func (p routeEstimates) selectRoute(repo, source, complexity string, repair bool) TaskEstimate {
	return p.selectStage(repo, source, complexity, repair, false)
}

func (p routeEstimates) selectStage(repo, source, complexity string, repair, reviewOnly bool) TaskEstimate {
	if repair || source == "ci" {
		complexity = "complex"
	}
	index := p.match(repo, source, complexity)
	cost := func(price routeEstimate) float64 {
		if reviewOnly {
			if repair {
				return price.reviewRepair
			}
			return price.reviewFirst
		}
		if repair {
			return price.repair
		}
		return price.first
	}
	rates := p.rates(repo, source)
	limit := rates.prices[index].cap
	quote := func(i int) float64 {
		amount := cost(rates.prices[i])
		if limit == 0 || amount <= limit {
			return amount
		}
		// Older settings can rely on a cheaper default team. Never let a
		// rounding correction raise the required budget above a configured
		// daily ceiling. Today's spend must not influence model selection.
		if i != 0 && (p.daily > 0 && p.daily < limit || p.repoDaily[repo] > 0 && p.repoDaily[repo] < limit) {
			return amount
		}
		if exceedsCostCeiling(cost(rates.precise[i]), limit) {
			return amount
		}
		// An admitted bulk quote must fit its cap even for old readers.
		return limit
	}
	choice := TaskEstimate{Route: index, Complexity: complexity, AttemptUSD: quote(index), MaxAttemptUSD: limit}
	if limit > 0 && choice.AttemptUSD > limit {
		choice.Route, choice.MatchedRoute, choice.AttemptUSD = 0, index, quote(0)
		choice.Blocked = choice.AttemptUSD > limit
	}
	return choice
}

func (p routeEstimates) forRepo(repo string) float64 {
	// Keep existing full-task configuration valid. A conditional review
	// can exceed a day's budget and must be checked at confirmation.
	return p.repoMaximum(repo, false)
}

func (p routeEstimates) repoMaximum(repo string, includeReview bool) float64 {
	// Even when a cap blocks every dispatch, validate the unmodified team.
	base := p.prices[0]
	amount := max(base.first, base.repair)
	if p.scoped != nil {
		for source := range p.scoped.sources.named {
			base = p.rates(repo, source).prices[0]
			amount = max(amount, base.first, base.repair)
		}
	}
	if len(p.matches) == 0 {
		return amount
	}
	include := func(source string) {
		for _, complexity := range modelComplexities {
			if source == "ci" && complexity != "complex" {
				continue
			}
			amount = max(amount, p.selectRoute(repo, source, complexity, false).AttemptUSD)
			if includeReview {
				amount = max(amount, p.selectStage(repo, source, complexity, false, true).AttemptUSD)
			}
		}
		amount = max(amount, p.selectRoute(repo, source, "complex", true).AttemptUSD)
		if includeReview {
			amount = max(amount, p.selectStage(repo, source, "complex", true, true).AttemptUSD)
		}
	}
	include("") // legacy or unknown sources
	for _, source := range modelSources {
		include(source)
	}
	return amount
}

func (p routeEstimates) maximum(repos []Repo) float64 {
	return p.maxFor(repos, false)
}

func (p routeEstimates) displayMaximum(repos []Repo) float64 {
	return p.maxFor(repos, true)
}

func (p routeEstimates) maxFor(repos []Repo, includeReview bool) float64 {
	var amount float64
	for _, repo := range repos {
		amount = max(amount, p.repoMaximum(repo.Name, includeReview))
	}
	return amount
}
