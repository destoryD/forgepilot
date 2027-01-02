package pilot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"forgepilot/internal/agent"
)

// Provider addresses are deployed, never supplied by task text or model output.
// Each additional endpoint has its own credential and never inherits the primary key.
type Provider struct {
	ID        string `json:"id"`
	Endpoint  string `json:"endpoint"`
	Anonymous bool   `json:"anonymous,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
}
type OptionalAgent struct {
	agent.Profile
	Enabled bool `json:"enabled"`
}
type Specialist struct {
	AdviceFrom   AdviceSources          `json:"advice_from,omitzero"`
	Sources      SpecialistSources      `json:"sources,omitempty"`
	Repositories SpecialistRepositories `json:"repositories,omitempty"`
	When         string                 `json:"when,omitempty"`
	Parallel     bool                   `json:"parallel,omitempty"`
	DependsOn    []string               `json:"depends_on,omitempty"`
	OptionalAgent
	Name  string `json:"name"`
	Stage string `json:"stage"`
}
type AgentTeam struct {
	Main        agent.Profile `json:"main"`
	Reviewer    agent.Profile `json:"reviewer"`
	Planner     OptionalAgent `json:"planner"`
	Repair      OptionalAgent `json:"repair"`
	Specialists []Specialist  `json:"specialists,omitempty"`
}

var providerID = regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")

func (c Config) team() AgentTeam {
	if c.Team == nil {
		return AgentTeam{}
	}
	return *c.Team
}

func (c Config) protocol(provider string) string {
	for _, p := range c.Providers {
		if p.ID == provider {
			return p.Protocol
		}
	}
	return c.Protocol
}

func (c Config) validateAgents() error {
	if err := agent.ValidateProtocol(c.Protocol); err != nil {
		return err
	}
	// The deployed aliases remain selectable even while every active role
	// overrides them. Validate them independently of role inheritance.
	if c.Protocol == agent.ProtocolAgentSDK {
		if c.Model == "" {
			return errors.New("agent_sdk 需要默认 Agent 别名")
		}
		for _, model := range []string{c.Model, c.Reviewer} {
			if err := (agent.Profile{Model: model}).ValidateFor(c.Protocol); err != nil {
				return err
			}
		}
	}
	if err := c.ValidateModelKeyEnvs(); err != nil {
		return err
	}
	if len(c.Providers) > 8 {
		return errors.New("最多可配置 8 个额外模型服务商")
	}
	providers := map[string]bool{"": true}
	for _, p := range c.Providers {
		if !providerID.MatchString(p.ID) || p.ID == "default" || providers[p.ID] {
			return errors.New("模型服务商 ID 无效或重复")
		}
		u, err := url.Parse(p.Endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && IsLocal(u.Hostname()))) {
			return fmt.Errorf("%s 需要 HTTPS 或本机 HTTP 模型地址，地址不能包含密钥或查询参数", p.ID)
		}
		if err := agent.ValidateProtocol(p.Protocol); err != nil {
			return err
		}
		if p.Protocol == agent.ProtocolAgentSDK && p.Anonymous {
			return errors.New("agent_sdk 服务商必须使用独立密钥")
		}
		providers[p.ID] = true
	}
	team := c.team()
	if len(team.Specialists) > 6 {
		return errors.New("最多添加 6 个自定义子 Agent")
	}
	if err := c.validatePromptTemplates(); err != nil {
		return err
	}
	if _, err := c.promptRoles(); err != nil {
		return err
	}
	check := func(name string, p agent.Profile) error {
		if !providers[p.Provider] {
			return fmt.Errorf("%s 使用的模型服务商未部署", name)
		}
		if err := p.ValidateFor(c.protocol(p.Provider)); err != nil {
			return fmt.Errorf("%s 参数无效 (%w)", name, err)
		}
		if p.Fallback != nil {
			fb := (role{profile: p}).fallback()
			if !providers[fb.profile.Provider] {
				return fmt.Errorf("%s 备用服务商未部署", name)
			}
			protocol := c.protocol(fb.profile.Provider)
			if err := fb.profile.ValidateFor(protocol); err != nil {
				return fmt.Errorf("%s 备用参数无效 (%w)", name, err)
			}
			if p.Provider == fb.profile.Provider && agent.ModelID(protocol, p.Model) == agent.ModelID(protocol, fb.profile.Model) {
				return fmt.Errorf("%s 备用模型与主模型重复", name)
			}
		}
		return nil
	}
	for _, r := range []role{{"主 Agent", "code", team.Main}, {"审查", "review", team.Reviewer}, {"规划", "plan", team.Planner.Profile}, {"返修", "code", team.Repair.Profile}} {
		if err := check(r.name, r.profile); err != nil {
			return err
		}
	}
	if err := validateOrchestration(team); err != nil {
		return err
	}
	for _, s := range team.Specialists {
		for _, repo := range s.Repositories {
			if _, ok := c.repo(repo); !ok {
				return fmt.Errorf("%s 引用了未部署的仓库，请核对仓库名与大小写", s.Name)
			}
		}
		if err := check(s.Name, s.Profile); err != nil {
			return err
		}
	}
	// Check IDs after model inheritance, including cross-protocol roles.
	path := c.route(false)
	for _, r := range append(append([]role{path.writer, c.route(true).writer}, path.before...), path.after...) {
		if err := check(r.name, r.profile); err != nil {
			return err
		}
	}
	return c.validateModelRoutes(check)
}

func validSpecialistName(name string) bool {
	return name != "" && len(name) <= 64 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Keys are populated once, before the engine is made available to HTTP or Run.
func (e *Engine) SetProviderKeys(keys map[string]string) { e.providerKeys = maps.Clone(keys) }

type role struct {
	name, stage string
	profile     agent.Profile
}
type route struct {
	before, after []role
	writer        role
}

func (c Config) route(repair bool) route {
	team := c.team()
	main := team.Main.Model
	if main == "" {
		main = c.Model
	}
	resolve := func(name, stage string, p agent.Profile) role {
		if p.Model == "" && stage == "review" {
			p.Model = c.Reviewer
		}
		if p.Model == "" {
			p.Model = main
		}
		if p.InputPrice == 0 {
			p.InputPrice = c.InputPrice
		}
		if p.OutputPrice == 0 {
			p.OutputPrice = c.OutputPrice
		}
		return role{name, stage, p}
	}
	path := route{writer: resolve("主 Agent", "code", team.Main)}
	if repair && team.Repair.Enabled {
		path.writer = resolve("返修", "code", team.Repair.Profile)
	}
	if team.Planner.Enabled {
		path.before = append(path.before, resolve("规划", "plan", team.Planner.Profile))
	}
	path.after = append(path.after, resolve("审查", "review", team.Reviewer))
	// Resolve inheritance before selecting routes. A main-model choice
	// must not silently redirect the planner, reviewers or repair agent.
	if rule := c.activeRoute; rule != nil {
		if !repair || !team.Repair.Enabled {
			path.writer.profile = rule.Main.apply(path.writer.profile)
		}
		path.after[0].profile = rule.Reviewer.apply(path.after[0].profile)
	}
	for _, s := range team.Specialists {
		if !s.Enabled {
			continue
		}
		item := resolve(s.Name, s.Stage, s.Profile)
		if s.Stage == "plan" {
			path.before = append(path.before, item)
		} else {
			path.after = append(path.after, item)
		}
	}
	return path
}
func (r role) cost(u agent.Usage) float64 {
	total, _, _ := r.charges(u)
	return total
}

func (r role) charges(u agent.Usage) (total, cacheRead, cacheWrite float64) {
	u = u.Normalized()
	p := r.profile
	ordinary := u.Input - u.CacheRead - u.CacheWrite
	read, write := p.CacheReadPrice, p.CacheWritePrice
	if read == 0 {
		read = p.InputPrice
	}
	if write == 0 {
		write = p.InputPrice
	}
	cacheRead = float64(u.CacheRead) * read
	cacheWrite = float64(u.CacheWrite) * write
	input := float64(ordinary)*p.InputPrice + cacheRead + cacheWrite
	if read == p.InputPrice && write == p.InputPrice {
		input = float64(u.Input) * p.InputPrice
	}
	return (input + float64(u.Output)*p.OutputPrice) / 1e6, cacheRead / 1e6, cacheWrite / 1e6
}
func (r role) fallback() role {
	f := r.profile.Fallback
	r.profile.Fallback = nil
	r.profile.RateLimitRetries, r.profile.RetryDelaySeconds = 0, 0
	r.profile.Provider, r.profile.Model = f.Provider, f.Model
	// Never apply a primary route's cache discount to the fallback.
	r.profile.CacheReadPrice, r.profile.CacheWritePrice = f.CacheReadPrice, f.CacheWritePrice
	if f.InputPrice > 0 {
		r.profile.InputPrice = f.InputPrice
	}
	if f.OutputPrice > 0 {
		r.profile.OutputPrice = f.OutputPrice
	}
	return r
}

func (r role) estimate() float64 {
	total := r.callEstimate()
	if r.profile.Fallback != nil {
		total += r.fallback().callEstimate()
	}
	return total
}
func (r role) callEstimate() float64 {
	ctx, out := r.profile.ContextKiB, r.profile.TaskOutputLimit(r.stage)
	if ctx == 0 {
		ctx = 48
		if r.stage == "review" {
			ctx = 64
		}
	}
	// The mix of uncached input, reads and writes is unknown at admission.
	// Reserve every input token at the highest configured rate for this route.
	r.profile.InputPrice = max(r.profile.InputPrice, r.profile.CacheReadPrice, r.profile.CacheWritePrice)
	return r.cost(agent.Usage{Input: ctx*1024 + 2656, Output: out})
}
func (c Config) reservation() float64 {
	return c.routeEstimates().maximum(c.Repos)
}

func (e *Engine) clientFor(cfg Config, p agent.Profile) (Models, error) {
	// Compose operator guidance using the immutable dispatch snapshot.
	// Protocol adapters keep their fixed system instructions separate.
	prompt, err := cfg.effectivePrompt(p)
	if err != nil {
		return nil, err
	}
	p.Prompt, p.PromptTemplate = prompt, ""
	base, ok := e.models.(*agent.Client)
	if !ok {
		if p.Provider != "" {
			return nil, errors.New("模型适配器不支持额外服务商")
		}
		return e.models, nil
	}
	client := *base
	client.Options = p
	client.Protocol = cfg.protocol(p.Provider)
	keyID := p.Provider
	if keyID == "" {
		keyID = "default"
	}
	client.KeyPool = e.providerPools[keyID]
	if len(cfg.ModelKeyEnvs[keyID]) > 0 && client.KeyPool == nil {
		return nil, errors.New("模型服务商凭据尚未加载")
	}
	client.Model, client.ReviewModel = p.Model, p.Model
	if p.Provider == "" {
		client.BaseURL = cfg.Endpoint
		return &client, nil
	}
	for _, provider := range cfg.Providers {
		if provider.ID != p.Provider {
			continue
		}
		client.BaseURL, client.APIKey = provider.Endpoint, ""
		if !provider.Anonymous {
			client.APIKey = e.providerKeys[provider.ID]
			if client.APIKey == "" {
				return nil, fmt.Errorf("服务商 %s 缺少独立密钥", provider.ID)
			}
		}
		return &client, nil
	}
	return nil, errors.New("未知服务商")
}

type CallRecord struct {
	ReviewRejected   reviewDecision   `json:"review_rejected,omitempty"`
	GoalContextFiles goalFileCount    `json:"goal_context_files,omitempty"`
	RateLimitRetries agent.RetryCount `json:"rate_limit_retries,omitempty"`
	Estimated        bool             `json:"estimated,omitempty"`
	Fallback         bool             `json:"fallback,omitempty"`
	Time             time.Time        `json:"time"`
	Attempt          int              `json:"attempt"`
	Name             string           `json:"name"`
	Stage            string           `json:"stage"`
	Provider         string           `json:"provider"`
	Model            string           `json:"model"`
	Usage            agent.Usage      `json:"usage"`
	Cost             float64          `json:"cost_usd"`
	CacheReadUSD     float64          `json:"cache_read_usd,omitempty"`
	CacheWriteUSD    float64          `json:"cache_write_usd,omitempty"`
	Duration         int64            `json:"duration_ms"`
	Status           string           `json:"status"`
}

// Settle before entering another stage. A lost worker can no longer erase
// charges from earlier calls. Never release another worker's reservation.
func (e *Engine) recordCall(id string, rec CallRecord, estimate float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.recordCallLocked(id, rec, estimate)
}

// Used for normal settlement and one-time recovery. Daily accounting is
// separate: an uncertain call belongs to the UTC day on which it started.
func (e *Engine) appendCall(t *Task, rec CallRecord) {
	e.recordAttemptCall(t, rec)
	t.Calls = append(t.Calls, rec)
	if n := len(t.Calls) - taskCallLimit; n > 0 {
		for _, retired := range t.Calls[:n] {
			e.db.archiveCall(t.Repo, "task", retired, false)
		}
		t.Calls = t.Calls[n:]
	}
	if len(t.Calls) == taskCallLimit {
		e.db.markFullTail()
	}
	t.Cost = t.charges.book(t.Cost, rec.Cost)
}

func (e *Engine) recordCallLocked(id string, rec CallRecord, estimate float64) error {
	t := e.find(id)
	release := min(e.settleChargeLocked(id, t.Repo, &rec, estimate, now()), t.reservation)
	e.appendCall(t, rec)
	if holds := e.allowance.claims[id]; holds[rec.Name] != nil {
		// Settlement can only reduce the admitted reservation.
		t.reservation = min(t.reservation, reservedForTask(holds))
	} else {
		// An unattributed call has no role balance from which to rebuild.
		t.reservation -= release
	}
	e.setReservation(id, t.reservation)
	if e.save() != nil {
		return errors.New("模型用量未能写入，调度已暂停")
	}
	return nil
}

type planner interface {
	Plan(context.Context, agent.Task) (agent.Plan, error)
}

var errAdapterPanic = errors.New("模型适配器异常")
var errModelReplyLost = errors.New(unconfirmedReply)

// Restrict recovery to the adapter callback, including parallel role calls.
// Never format the panic value or intercept engine, accounting or storage faults.
func requestModel(client Models, fn func(Models) (agent.Usage, error)) (usage agent.Usage, err error) {
	returned := false
	defer func() {
		if !returned {
			// Even panic(nil) with GODEBUG=panicnil=1 is not a response.
			_ = recover()
			err = errAdapterPanic
		}
	}()
	usage, err = fn(client)
	returned = true
	return
}

// Every call is bound to the immutable dispatch snapshot. Approval replays
// bypass this path entirely. Never expose prompts, source or keys in the trace.
func (e *Engine) invoke(ctx context.Context, t Task, r role, fn func(Models) (agent.Usage, error)) error {
	err := e.callModel(ctx, t, r, fn, false)
	if err != nil && ctx.Err() == nil && r.profile.Fallback != nil && agent.IsTransient(err) {
		return e.callModel(ctx, t, r.fallback(), fn, true)
	}
	return err
}
func (e *Engine) callModel(ctx context.Context, t Task, r role, fn func(Models) (agent.Usage, error), fallback bool) error {
	cfg := *t.dispatch
	status := "running"
	if r.stage == "review" {
		status = "reviewing"
	}
	provider := r.profile.Provider
	if provider == "" {
		provider = "default"
	}
	model := r.profile.Model
	if model == "" && cfg.Mode == "demo" {
		model = "内置样例"
	}
	msg := r.name + " · " + provider + " / " + model
	if fallback {
		msg = "服务暂不可用，切换备用模型 · " + msg
	}
	rec := CallRecord{Fallback: fallback, Attempt: t.Attempt, Name: r.name, Stage: r.stage, Provider: provider, Model: model, Status: "simulated"}
	if cfg.Mode == "demo" {
		if err := e.stage(ctx, t.ID, status, "模拟 "+msg, nil, ""); err != nil {
			return err
		}
		return e.recordCall(t.ID, rec, 0)
	}
	release, err := e.acquireModel(ctx, t, r)
	if err != nil {
		return err
	}
	defer release()
	client, err := e.clientFor(cfg, r.profile)
	if err != nil {
		return err
	}
	if err := e.checkIssue(ctx, t); err != nil {
		return err
	}
	intent, err := e.beginCall(ctx, t, status, msg, rec, r)
	if err != nil {
		return err
	}
	if adapter, ok := client.(*agent.Client); ok && (r.profile.RateLimitRetries > 0 || adapter.KeyPool != nil) {
		adapter.BeforeRetry = func(ctx context.Context) error {
			return e.recheckModelRetry(ctx, t, r, intent)
		}
	}
	start := time.Now()
	var usage agent.Usage
	if err = ctx.Err(); err == nil {
		usage, err = requestModel(client, fn)
		if err == errAdapterPanic {
			// Keep this intent durable until all siblings have returned.
			// No fallback, no intermediate save that could requeue this task.
			return err
		}
	}
	usage = usage.Normalized()
	rec.Duration = time.Since(start).Milliseconds()
	rec.Usage = usage
	rec.RateLimitRetries, rec.Usage.RateLimitRetries = usage.RateLimitRetries, 0
	if n := usage.GoalContextFiles; n > 0 && n <= len(t.goalPaths) && (r.stage == "plan" || r.stage == "code") &&
		cfg.Workflow != nil && n <= int(cfg.Workflow.GoalContextFiles) {
		rec.GoalContextFiles = goalFileCount(n)
	}
	rec.Usage.GoalContextFiles = 0
	rec.Estimated = usage.Estimated
	rec.Usage.Estimated = false
	rec.Cost, rec.CacheReadUSD, rec.CacheWriteUSD = r.charges(usage)
	rec.Status = "ok"
	if err != nil {
		// An explicit verdict is a completed generation. Keep the refusal
		// for the workflow, but release any unused fallback reservation.
		// Wrapped or joined failures cannot establish a clean verdict.
		if refusal, ok := err.(*reviewRefusal); ok && refusal != nil && r.stage == "review" && refusal.role == r.name {
			rec.ReviewRejected = true
		} else {
			rec.Status = "failed"
		}
	}
	if agent.UncertainResult(err) {
		return e.holdLostResponse(intent, rec, err)
	}
	if saveErr := e.completeCall(intent, rec, terminalModelFailure(err)); saveErr != nil {
		return saveErr
	}
	if err != nil {
		return fmt.Errorf("%s: %w", r.name, err)
	}
	return nil
}

func (e *Engine) draft(ctx context.Context, t Task, path route, req *agent.Task) (agent.Proposal, error) {
	if err := e.runAdvisors(ctx, t, path, req); err != nil {
		return agent.Proposal{}, err
	}
	var proposal agent.Proposal
	err := e.invoke(ctx, t, path.writer, func(client Models) (agent.Usage, error) {
		var err error
		proposal, err = client.Propose(ctx, *req)
		return proposal.Usage, err
	})
	if t.dispatch.Mode == "demo" {
		proposal = example(t.Source)
	}
	return proposal, err
}

func (e *Engine) inspect(ctx context.Context, t Task, path route, req agent.Task, p agent.Proposal) (string, error) {
	return e.runReviewers(ctx, t, path.after, req, p)
}
