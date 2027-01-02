package pilot

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"forgepilot/internal/agent"
)

const (
	providerCooldown     = 30 * time.Second
	providerCatalogLimit = 1024
)

var (
	ErrProviderDemo     = errors.New("演示模式不连接模型服务")
	ErrProviderUnknown  = errors.New("请选择已部署的模型服务商")
	ErrProviderBusy     = errors.New("此服务商正在检查目录")
	ErrProviderCooldown = errors.New("检查过于频繁，请稍后重试")
)

// ProviderOverview contains no endpoint paths, credential references, prompts,
// repository names, task data or model IDs obtained from the remote catalog.
type ProviderOverview struct {
	Mode       string            `json:"mode"`
	Message    string            `json:"message"`
	Providers  []ProviderSummary `json:"providers"`
	Unassigned ProviderUsage     `json:"unassigned"`
}

type ProviderSummary struct {
	CheckBlocked  bool                 `json:"check_blocked,omitempty"`
	ID            string               `json:"id"`
	Protocol      string               `json:"protocol"`
	Host          string               `json:"host"`
	Anonymous     bool                 `json:"anonymous"`
	Keys          ProviderKeys         `json:"keys"`
	Bindings      []ProviderBinding    `json:"bindings"`
	Usage         ProviderUsage        `json:"usage"`
	ModelUsage    []ProviderModelUsage `json:"model_usage,omitempty"`
	Checking      bool                 `json:"checking"`
	LastCheck     *ProviderCheck       `json:"last_check,omitempty"`
	keyGeneration uint64
}

type ProviderKeys struct {
	Total     int    `json:"total"`
	Preferred int    `json:"preferred"`
	Rejected  uint64 `json:"rejected"`
	Limited   uint64 `json:"limited"`
	Switches  uint64 `json:"switches"`
}

type ProviderBinding struct {
	Name                  string   `json:"name"`
	Stage                 string   `json:"stage"`
	Model                 string   `json:"model"`
	Fallback              bool     `json:"fallback"`
	Route                 int      `json:"route"`
	When                  string   `json:"when,omitempty"`
	Sources               []string `json:"sources,omitempty"`
	Complexity            string   `json:"complexity,omitempty"`
	RepoScoped            bool     `json:"repo_scoped,omitempty"`
	Matched               *bool    `json:"matched,omitempty"`
	RequestedOutputTokens int      `json:"requested_output_tokens,omitempty"`
	MaxOutputTokens       int      `json:"max_output_tokens,omitempty"`

	// Distinguish changes between two scoped repositories without
	// including either the name or its digest in the API response.
	repoDigest string
}

func (b ProviderBinding) matchKey() string {
	b.Matched = nil
	b.MaxOutputTokens = 0
	return digest(b) + b.repoDigest
}

type ProviderCheck struct {
	Stale      bool      `json:"stale,omitempty"`
	KeyNumber  int       `json:"key_number"`
	At         time.Time `json:"at"`
	RetryAt    time.Time `json:"retry_at"`
	Duration   int64     `json:"duration_ms"`
	Status     string    `json:"status"`
	ModelCount int       `json:"model_count"`
	Limited    bool      `json:"limited"`
}

type ProviderUsage struct {
	UsageCalls         int     `json:"usage_calls"`
	CacheReportedCalls int     `json:"cache_reported_calls"`
	RateLimitRetries   int     `json:"rate_limit_retries"`
	Calls              int     `json:"calls"`
	Errors             int     `json:"errors"`
	Estimated          int     `json:"estimated"`
	PlanningCalls      int     `json:"planning_calls"`
	Input              int64   `json:"prompt_tokens"`
	Output             int64   `json:"completion_tokens"`
	CacheRead          int64   `json:"cache_read_tokens"`
	CacheWrite         int64   `json:"cache_write_tokens"`
	Cost               float64 `json:"cost_usd"`
	CacheReadUSD       float64 `json:"cache_read_usd"`
	CacheWriteUSD      float64 `json:"cache_write_usd"`
	DurationSamples    int     `json:"duration_samples"`
	P50                int64   `json:"p50_ms"`
	P95                int64   `json:"p95_ms"`
}

// Only immutable, bounded results indexed by deployed ID. Matching keys
// are hashes of configured bindings, never entries from the remote catalog.
type providerCheckState struct {
	checking      bool
	until         time.Time
	last          ProviderCheck
	matches       map[string]providerMatch
	keyGeneration uint64
}

type providerMatch struct {
	found           bool
	maxOutputTokens int
}

type providerTotals struct {
	usage     ProviderUsage
	durations []int64
	charges   costSum
	reads     costSum
	writes    costSum
}

// Keep the sums beside the latency samples so a newly split model
// group inherits the same accumulated precision as the provider.
func (t *providerTotals) record(c *CallRecord, planning, estimated bool) bool {
	u := &t.usage
	switch c.Status {
	case "ok":
	case "failed", "interrupted":
		u.Errors++
	default:
		return false // simulated, still in progress or an unrecognized legacy status
	}
	u.Calls++
	u.RateLimitRetries += int(c.RateLimitRetries)
	if planning {
		u.PlanningCalls++
	}
	if estimated {
		u.Estimated++
	}
	tokens := c.Usage.Normalized()
	if tokens.Input > 0 || tokens.Output > 0 {
		u.UsageCalls++
		if tokens.CacheReported() {
			u.CacheReportedCalls++
		}
	}
	addTokens := func(total *int64, n int) {
		*total += min(math.MaxInt64-*total, int64(n))
	}
	addTokens(&u.Input, tokens.Input)
	addTokens(&u.Output, tokens.Output)
	addTokens(&u.CacheRead, tokens.CacheRead)
	addTokens(&u.CacheWrite, tokens.CacheWrite)
	t.charges.add(c.Cost)
	t.reads.add(c.CacheReadUSD)
	t.writes.add(c.CacheWriteUSD)
	// Recovery placeholders are not zero-latency samples. The same
	// distinction applies to standalone planning and ordinary task calls.
	return c.Status != "interrupted" && c.Duration >= 0 && (!estimated || tokens.Input > 0 || tokens.Output > 0)
}

func (t *providerTotals) result() ProviderUsage {
	u := t.usage
	u.Cost, u.CacheReadUSD, u.CacheWriteUSD = t.charges.value(), t.reads.value(), t.writes.value()
	if n := len(t.durations); n != 0 {
		slices.Sort(t.durations)
		u.DurationSamples = n
		u.P50 = t.durations[(n-1)/2]
		u.P95 = t.durations[n-1-n/20] // nearest rank, ceil(.95*n)-1
	}
	return u
}

// Read only retained task calls (including archived tasks) and standalone
// planning receipts. Attempt history is a second copy of the same calls.
// Capture immutable call slice headers and copy the mutable planning
// receipts under the lock. Sum and sort only after releasing the scheduler.
func (e *Engine) providerSnapshot() (ProviderOverview, map[string]providerCheckState) {
	e.mu.Lock()
	cfg := e.cfg
	out := ProviderOverview{Mode: cfg.Mode, Providers: []ProviderSummary{}}
	if cfg.Mode != "live" {
		e.mu.Unlock()
		out.Message = "演示模式仅使用内置样例，未连接模型服务商，无法检查目录。"
		return out, nil
	}
	checks := maps.Clone(e.providerChecks)
	calls := make([][]CallRecord, 0, len(e.db.Tasks))
	for _, task := range e.db.Tasks {
		if len(task.Calls) > 0 {
			calls = append(calls, task.Calls)
		}
	}
	plans := make([]PlanRecord, len(e.db.Plans))
	for i := range e.db.Plans {
		plans[i] = e.db.Plans[i].PlanRecord
	}
	e.mu.Unlock()
	out.Providers = e.configuredProviders(cfg)
	totals := make(map[string]*providerRollup, len(out.Providers))
	for i := range out.Providers {
		p := &out.Providers[i]
		p.CheckBlocked = p.ID != "default" && e.providerLabel(p.ID) == hiddenProviderLabel
		totals[p.ID] = newProviderRollup(p)
	}
	var unassigned providerRollup
	bucket := func(id string) *providerRollup {
		if t := totals[id]; t != nil {
			return t
		}
		return &unassigned
	}
	for _, rows := range calls {
		for i := range rows {
			c := &rows[i]
			bucket(c.Provider).add(c, false, c.Estimated)
		}
	}
	for i := range plans {
		p := &plans[i]
		bucket(p.Call.Provider).add(&p.Call, true, p.Estimated || p.Call.Estimated)
	}
	out.Unassigned = unassigned.total.result()
	for i := range out.Providers {
		p := &out.Providers[i]
		totals[p.ID].fill(p)
		if p.CheckBlocked {
			p.ID = hiddenProviderLabel
		}
	}
	return out, checks
}

// ProviderOverview never makes a request, alters scheduling or writes state.
// Health counters reflect actual key rotation since the process started.
func (e *Engine) ProviderOverview() ProviderOverview {
	out, checks := e.providerSnapshot()
	for i := range out.Providers {
		p := &out.Providers[i]
		if p.CheckBlocked {
			continue
		}
		check := checks[p.ID]
		p.Checking = check.checking
		if !check.last.At.IsZero() {
			p.LastCheck = &check.last
			// A return to the same ordinal cannot revive earlier matches.
			if check.last.KeyNumber != p.Keys.Preferred || check.keyGeneration != p.keyGeneration {
				p.LastCheck.Stale = check.last.Status == "ok" && check.last.ModelCount > 0
				continue
			}
			if check.checking {
				continue
			}
			for j := range p.Bindings {
				binding := &p.Bindings[j]
				if match, known := check.matches[binding.matchKey()]; known {
					binding.Matched = &match.found
					binding.MaxOutputTokens = match.maxOutputTokens
				}
			}
		}
	}
	return out
}

const hiddenProviderLabel = "已隐藏"

// Credentials are fixed at deployment. Redact even a deployment mistake
// where a model or specialist name contains a credential from another pool.
func (e *Engine) providerLabel(s string) string {
	if s == "" || strings.Contains(s, "://") || strings.HasPrefix(s, "//") ||
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 ||
		agent.SensitivePrompt(s) || e.containsModelCredential(s) {
		return hiddenProviderLabel
	}
	return s
}

func (e *Engine) configuredProviders(cfg Config) []ProviderSummary {
	rows := make([]ProviderSummary, 0, 1+len(cfg.Providers))
	indices := make(map[string]int, len(cfg.Providers)+1)
	add := func(p Provider, hasKey bool) {
		id := p.ID
		if id == "" {
			id = "default"
		}
		row := ProviderSummary{ID: id, Protocol: p.Protocol, Anonymous: p.Anonymous, Bindings: []ProviderBinding{}}
		if row.Protocol == "" {
			row.Protocol = "openai"
		}
		if endpoint, err := url.Parse(p.Endpoint); err == nil {
			row.Host = e.providerLabel(endpoint.Host)
		}
		if !row.Anonymous {
			if pool := e.providerPools[id]; pool != nil {
				h, generation := pool.HealthWithGeneration()
				row.keyGeneration = generation
				row.Keys = ProviderKeys{Total: h.Total, Preferred: h.Preferred, Rejected: h.Rejected, Limited: h.Limited, Switches: h.Switches}
			} else if hasKey {
				row.Keys = ProviderKeys{Total: 1, Preferred: 1}
			}
		}
		indices[p.ID] = len(rows)
		rows = append(rows, row)
	}
	base, _ := e.models.(*agent.Client)
	hasKey := base != nil && base.APIKey != ""
	add(Provider{Endpoint: cfg.Endpoint, Protocol: cfg.Protocol, Anonymous: !hasKey && e.providerPools["default"] == nil}, hasKey)
	for _, p := range cfg.Providers {
		add(p, e.providerKeys[p.ID] != "")
	}
	appendBinding := func(r role, b ProviderBinding) {
		i, ok := indices[r.profile.Provider]
		if !ok {
			return
		}
		b.Name = e.providerLabel(r.name)
		b.Stage = r.stage
		b.Model = e.providerLabel(r.profile.Model)
		b.Sources = slices.Clone(b.Sources)
		if rows[i].Protocol == agent.ProtocolAgentSDK && b.Name != hiddenProviderLabel && b.Model != hiddenProviderLabel {
			if r.stage == "goal" {
				b.RequestedOutputTokens = goalOutputLimit(r.profile)
			} else {
				b.RequestedOutputTokens = r.profile.TaskOutputLimit(r.stage)
			}
		}
		rows[i].Bindings = append(rows[i].Bindings, b)
	}
	bind := func(r role, b ProviderBinding) {
		appendBinding(r, b)
		if r.profile.Fallback != nil {
			b.Fallback = true
			appendBinding(r.fallback(), b)
		}
	}
	team := cfg.team()
	specialists := make(map[string]ProviderBinding, len(team.Specialists))
	for _, s := range team.Specialists {
		if s.Enabled {
			b := ProviderBinding{When: s.When, Sources: s.Sources, RepoScoped: s.Repositories != nil}
			if b.RepoScoped {
				b.repoDigest = digest(s.Repositories)
			}
			specialists[s.Name] = b
		}
	}
	var writer ProviderBinding
	if team.Repair.Enabled {
		writer.When = "first"
	}
	path := cfg.route(false)
	bind(path.writer, writer)
	for _, r := range path.before {
		bind(r, specialists[r.name])
	}
	for _, r := range path.after {
		bind(r, specialists[r.name])
	}
	if team.Repair.Enabled {
		bind(cfg.route(true).writer, ProviderBinding{When: "repair"})
	}
	if team.Planner.Enabled {
		// Standalone goal planning uses only the planner's primary model.
		r := path.before[0]
		r.stage = "goal"
		appendBinding(r, ProviderBinding{})
	}
	for i, rule := range cfg.ModelRoutes {
		b := ProviderBinding{Route: i + 1, Complexity: rule.Complexity, RepoScoped: rule.Repo != ""}
		if b.RepoScoped {
			b.repoDigest = digest(rule.Repo)
		}
		if rule.Source != "" {
			b.Sources = []string{rule.Source}
		}
		routed := cfg.withModelRoute(i + 1).route(false)
		if rule.Main != nil {
			main := b
			main.When = writer.When
			bind(routed.writer, main)
		}
		if rule.Reviewer != nil {
			bind(routed.after[0], b)
		}
	}
	return rows
}

func (e *Engine) startProviderCheck(id string) (Config, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.Mode != "live" {
		return Config{}, ErrProviderDemo
	}
	if id != "default" && (!slices.ContainsFunc(e.cfg.Providers, func(p Provider) bool { return p.ID == id }) || e.providerLabel(id) == hiddenProviderLabel) {
		return Config{}, ErrProviderUnknown
	}
	check := e.providerChecks[id]
	if check.checking {
		return Config{}, ErrProviderBusy
	}
	if time.Now().Before(check.until) {
		return Config{}, ErrProviderCooldown
	}
	if e.providerChecks == nil {
		e.providerChecks = make(map[string]providerCheckState)
	}
	check.checking = true
	e.providerChecks[id] = check
	return e.cfg, nil
}

// A nonempty result is subject to both the adapter's limits and this
// view's independent cap. An incomplete list cannot prove absence.
func (c *providerCheckState) compare(p ProviderSummary, ids []string, limits map[string]int) {
	c.last.Status = "ok"
	keep := make(map[string]bool, min(providerCatalogLimit, len(ids)))
	for _, id := range ids {
		if len(keep) == providerCatalogLimit {
			c.last.Limited = true
			break
		}
		if agent.SensitivePrompt(id) {
			c.last.Limited = true
			continue
		}
		keep[id] = true
	}
	c.last.ModelCount = len(keep)
	if len(keep) == 0 {
		return
	}
	c.matches = make(map[string]providerMatch, len(p.Bindings))
	for _, b := range p.Bindings {
		if b.Model == hiddenProviderLabel || b.Name == hiddenProviderLabel {
			continue
		}
		id := agent.ModelID(p.Protocol, b.Model)
		found := keep[id]
		if found || !c.last.Limited {
			match := providerMatch{found: found}
			if found && b.RequestedOutputTokens > 0 {
				match.maxOutputTokens = limits[id]
			}
			c.matches[b.matchKey()] = match
		}
	}
}

// The network call runs without e.mu. Always release this provider's seat,
// including on cancellation. A failed check replaces any previous matches.
func (e *Engine) runProviderCheck(ctx context.Context, cfg Config, id string) {
	started := time.Now()
	result := providerCheckState{last: ProviderCheck{Status: "failed"}}
	defer func() {
		finished := time.Now()
		result.until = finished.Add(providerCooldown)
		result.last.At = finished.UTC()
		result.last.RetryAt = result.until.UTC()
		result.last.Duration = finished.Sub(started).Milliseconds()
		e.mu.Lock()
		e.providerChecks[id] = result
		e.mu.Unlock()
	}()
	provider := id
	if provider == "default" {
		provider = ""
	}
	ai, err := e.catalogClient(provider)
	if err != nil {
		return
	}
	catalog, err := ai.InspectCatalog(ctx)
	result.last.KeyNumber = catalog.KeyNumber
	result.keyGeneration = catalog.KeyGeneration
	if err != nil || ctx.Err() != nil {
		return
	}
	if !catalog.Supported {
		result.last.Status = "unsupported"
		return
	}
	ids := e.visibleModelIDs(catalog.IDs)
	result.last.Limited = catalog.Limited || len(ids) != len(catalog.IDs)
	for _, p := range e.configuredProviders(cfg) {
		if p.ID == id {
			result.compare(p, ids, catalog.OutputLimits)
			return
		}
	}
}

// CheckProvider only reads the deployed catalog. Upstream errors and model
// names are never returned. Admission errors are safe to present verbatim.
func (e *Engine) CheckProvider(ctx context.Context, id string) (ProviderSummary, error) {
	cfg, err := e.startProviderCheck(id)
	if err != nil {
		return ProviderSummary{}, err
	}
	e.runProviderCheck(ctx, cfg, id)
	for _, p := range e.ProviderOverview().Providers {
		if p.ID == id {
			return p, nil
		}
	}
	return ProviderSummary{}, ErrProviderUnknown
}
