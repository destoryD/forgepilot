package pilot

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"forgepilot/internal/agent"
)

type PlanInput struct {
	Repo string `json:"repo"`
	agent.GoalBrief
	ContextPaths planPaths `json:"context_paths,omitempty"`
}
type PlanRequest struct {
	PlanInput
	Revision         string             `json:"revision"`
	Key              string             `json:"idempotency_key"`
	Confirm          bool               `json:"confirm"`
	ContextConfirmed planContextConfirm `json:"context_confirmed,omitempty"`
}
type PlanQuote struct {
	ReceiptWindow string  `json:"receipt_window"`
	Revision      string  `json:"revision"`
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Estimate      float64 `json:"estimate_usd"`
	Remaining     int     `json:"remaining"`
	*PlanIndexPreview
}
type PlanResult struct {
	Steps     []GoalStep `json:"steps"`
	Provider  string     `json:"provider"`
	Model     string     `json:"model"`
	Cost      float64    `json:"cost_usd"`
	Estimated bool       `json:"estimated"`
	Replayed  bool       `json:"replayed"`
	Remaining int        `json:"remaining"`
}

type goalModel interface {
	ValidateGoalBrief(agent.GoalBrief) error
	Decompose(context.Context, agent.GoalBrief) (agent.GoalDraft, error)
}
type planOffer struct {
	PlanQuote
	brief  agent.GoalBrief
	scope  string
	client goalModel
	role   role
	seat   *modelSeat
}

func (e *Engine) runningCount() int {
	n := len(e.active)
	if e.planCancel != nil {
		n++
	}
	return n
}

// Standalone decomposition and the provider overview must agree even when
// the planner's regular task profile inherits a different default.
func goalOutputLimit(p agent.Profile) int {
	return tighterCap(p.MaxTokens, agent.GoalMaxTokens)
}

// A valid task planner can still be too expensive for a standalone goal.
// Test the fixed ceilings against an empty day before suggesting a wait.
func (e *Engine) planBudgetError(cost float64, p *agent.Profile, load repoLoad) error {
	fixed := func(scope string) error {
		return fmt.Errorf("独立目标拆解需预留 $%g，超过%s预算上限。请提高该上限或调低规划模型的输出上限后重新预览", cost, scope)
	}
	remaining := func(scope string) error {
		return fmt.Errorf("独立目标拆解需预留 $%g，%s今日剩余预算不足。请等待在途调用结算或 UTC 次日预算重置后重新预览", cost, scope)
	}
	switch {
	case p.AttemptUSD > 0 && exceedsCostCeiling(cost, p.AttemptUSD):
		return fixed("规划角色单次")
	case !canReserveDaily(0, cost, e.cfg.Budget):
		return fixed("全局每日")
	case !canReserveDaily(0, cost, load.Budget):
		return fixed("仓库每日")
	case p.DailyUSD > 0 && !canReserveDaily(0, cost, p.DailyUSD):
		return fixed("规划角色每日")
	case !canReserveDaily(e.db.Spent+e.reserved, cost, e.cfg.Budget):
		return remaining("全局")
	case !canReserveDaily(load.Spent+load.Reserved, cost, load.Budget):
		return remaining("仓库")
	case p.DailyUSD > 0 && !canReserveDaily(e.dailyCommitted("planner"), cost, p.DailyUSD):
		return remaining("规划角色")
	}
	return nil
}

// Use the configured planner's primary model and pricing only. No source,
// history, free-form instructions or credentials are added to the brief.
func (e *Engine) offerLocked(input planSelection) (planOffer, error) {
	var offer planOffer
	if e.db.needsReview() {
		return offer, ErrRestoreRequired
	}
	if e.cfg.Mode != "live" || !e.cfg.team().Planner.Enabled {
		return offer, errors.New("请在实仓模式启用规划 Agent 后再拆解目标")
	}
	if e.fault != nil || e.db.Paused {
		return offer, errors.New("调度暂停或存储异常，暂不发起规划调用")
	}
	if _, ok := e.cfg.repo(input.Repo); !ok || e.disabled(input.Repo) {
		return offer, errors.New("请选择已启用的仓库")
	}
	r := e.cfg.route(false).before[0]
	p := &r.profile
	p.Fallback, p.Prompt, p.PromptTemplate, p.ContextKiB = nil, "", "", agent.GoalContextKiB
	p.MaxTokens = goalOutputLimit(*p)
	p.Timeout = tighterCap(p.Timeout, agent.GoalTimeoutSeconds)
	client, err := e.clientFor(e.cfg, *p)
	if err != nil {
		return offer, err
	}
	model, ok := client.(goalModel)
	if !ok {
		return offer, errors.New("该适配器不支持目标拆解")
	}
	var preview *PlanIndexPreview
	var sha string
	if input.scope != "" {
		preview, sha, err = e.planIndexQuoteLocked(input, model)
		if err != nil {
			return offer, err
		}
	} else if model.ValidateGoalBrief(input.GoalBrief) != nil {
		return offer, errors.New("目标名称限 1–120 个字符，说明最多 800 个字符，请移除敏感信息和控制字符")
	}
	cost := r.callEstimate()
	if !validCost(cost) || cost <= 0 || !goalField(p.Model, 256, false) {
		return offer, errors.New("请检查规划模型名称及单价")
	}
	if err := e.planBudgetError(cost, p, e.currentRepoLoad()[input.Repo]); err != nil {
		return offer, err
	}
	provider := p.Provider
	if provider == "" {
		provider = "default"
	}
	offer.PlanQuote = PlanQuote{Provider: provider, Model: p.Model, Estimate: cost, Remaining: max(0, e.cfg.Daily-e.db.Today)}
	// A price and brief can be identical after the history loses the only
	// evidence that a confirmation was already charged. Bind quotes to the
	// current retention window, independently of the idempotency key.
	if e.planWindow == "" {
		e.planWindow = digest(rand.Text())
	}
	offer.ReceiptWindow = e.planWindow
	revision := []any{"goal-plan-v2", input.PlanInput, offer.PlanQuote.Provider, p.Model, cost, e.started, e.db.Day, e.revision(), e.planWindow}
	if preview != nil {
		offer.PlanIndexPreview = preview
		revision = append(revision, input.scope, sha, preview)
	}
	offer.Revision = digest(revision)
	offer.brief, offer.scope = input.GoalBrief, input.scope
	offer.client, offer.role = model, r
	offer.seat = &modelSeat{slot: "planner", provider: p.Provider, model: agent.ModelID(e.cfg.protocol(p.Provider), p.Model), roleLimit: p.Concurrency, modelLimit: e.cfg.ModelConcurrency}
	return offer, nil
}

func (e *Engine) PreviewPlan(input PlanInput) (PlanQuote, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	selected, err := e.selectPlanLocked(input)
	if err != nil {
		return PlanQuote{}, err
	}
	offer, err := e.offerLocked(selected)
	return offer.PlanQuote, err
}

// A refresh, lost key or depleted budget must never force the administrator
// to authorize a second payment to recover an existing successful draft.
func (e *Engine) LookupPlan(input PlanInput) (PlanResult, error) {
	return e.lookupPlan(input, "")
}

var ErrPlanLookupKey = errors.New("请提供原规划请求的有效幂等键")

// LookupPlanByKey never falls back to another draft for the same brief.
// In particular, a miss is not authorization to invoke a model.
func (e *Engine) LookupPlanByKey(input PlanInput, key string) (PlanResult, error) {
	if !bulkKey.MatchString(key) {
		return PlanResult{}, ErrPlanLookupKey
	}
	return e.lookupPlan(input, planKeyDigest(key))
}

func planKeyDigest(key string) string {
	return digest([]string{planClaim, key})
}

func (e *Engine) lookupPlan(input PlanInput, key string) (PlanResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	_, configured := e.cfg.repo(input.Repo)
	selected, err := e.selectPlanLocked(input)
	if err == nil && configured && e.cfg.Mode == "live" && !e.disabled(input.Repo) && e.fault == nil {
		want := selected.requestDigest()
		for _, p := range e.db.Plans {
			if key != "" && p.Key != key {
				continue
			}
			if p.Repo == input.Repo && p.Request == want && p.Call.Status == "ok" && e.planStepsAllowedLocked(p, selected.scope, p.Steps) {
				return e.planResult(p, true)
			}
		}
	}
	if key != "" {
		return PlanResult{}, errors.New("未找到原请求的可用成功草稿，请核对规划记录和账单。本次查询未调用模型")
	}
	return PlanResult{}, errors.New("近期没有可用的成功草稿，请核对仓库、目标名称及说明")
}

// The planner holds one ordinary worker, repo, role and model seat. There
// is no paid background queue. Occupied seats reject before any write or call.
const planClaim = "goal/plan"

func (e *Engine) startPlan(ctx context.Context, cancel context.CancelFunc, req PlanRequest) (planOffer, PlanResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	var offer planOffer
	var result PlanResult
	if e.db.needsReview() {
		return offer, result, ErrRestoreRequired
	}
	if !req.Confirm || !bulkKey.MatchString(req.Key) || !accessDigest.MatchString(req.Revision) {
		return offer, result, errors.New("请先预览估价，确认模型调用并提供有效的幂等键")
	}
	if bool(req.ContextConfirmed) != (req.ContextPaths != nil) {
		return offer, result, errors.New("请核对是否发送所选路径，并单独确认本次选择")
	}
	if e.fault != nil || e.cfg.Mode != "live" {
		return offer, result, errors.New("规划服务暂不可用，请检查实仓模式及存储")
	}
	if _, ok := e.cfg.repo(req.Repo); !ok || e.disabled(req.Repo) {
		return offer, result, errors.New("请选择已启用的仓库")
	}
	selected, err := e.selectPlanLocked(req.PlanInput)
	if err != nil {
		return offer, result, err
	}
	key, request := planKeyDigest(req.Key), selected.requestDigest()
	for _, p := range e.db.Plans {
		if p.Key != key {
			continue
		}
		if p.Request != request || p.Repo != req.Repo {
			return offer, result, errors.New("此幂等键已用于其他规划请求")
		}
		if !e.planStepsAllowedLocked(p, selected.scope, p.Steps) {
			return offer, result, errors.New("当前权限或凭证不允许读取此草稿，未重新调用模型")
		}
		result, err := e.planResult(p, true)
		return offer, result, err
	}
	offer, err = e.offerLocked(selected)
	if err != nil {
		return offer, result, err
	}
	// Selecting context may have crossed midnight since the quote's daily
	// budget was read. Never persist a new-day commitment on that quote.
	at := now()
	quotedDay := e.db.Day
	e.dayAt(at)
	if offer.Revision != req.Revision || e.db.Day != quotedDay {
		return offer, result, errors.New("需求、进程、日期、配置或规划记录范围已变化，请先核对原请求和费用，再重新预览估价")
	}
	load := e.currentRepoLoad()[req.Repo]
	if e.planCancel != nil || e.runningCount() >= e.cfg.Workers || load.Running >= load.Workers || !e.allowance.available(offer.seat) {
		return offer, result, errors.New("规划、执行器或模型并发名额已满，请稍后使用原请求重试")
	}
	if ctx.Err() != nil {
		return offer, result, errors.New("请求已取消，未发起规划")
	}
	call := CallRecord{Time: e.chargeTime(at), Name: "规划", Stage: "goal", Model: offer.Model, Provider: offer.Provider, Attempt: 1, Status: "running"}
	receipt := planReceipt{Key: key, Request: request, PlanRecord: PlanRecord{Repo: req.Repo, Estimate: offer.Estimate, Call: call}}
	prior := e.db.Plans
	archive := e.db.TokenArchive
	if len(prior) == planHistoryLimit {
		retired := prior[len(prior)-1]
		e.db.TokenArchive = archive.clone()
		e.db.archiveCall(retired.Repo, "planning", retired.Call, retired.Estimated)
	}
	e.db.Plans = append([]planReceipt{receipt}, prior[:min(len(prior), planHistoryLimit-1)]...)
	if len(e.db.Plans) == planHistoryLimit {
		e.db.markFullTail()
	}
	// Persist the commitment and the authorization together *before* send.
	if e.saveAccess(e.accessCopy(), AdminEntry(), "goal.plan", key[:24]) != nil {
		e.db.Plans = prior
		e.db.TokenArchive = archive
		return offer, result, errors.New("无法保存规划授权，未发起模型调用")
	}
	if len(prior) == planHistoryLimit {
		// Retained keys still replay before quote validation. Invalidate
		// outstanding quotes only once the eviction is durable, before send.
		e.planWindow = ""
	}
	if e.allowance.claims == nil {
		e.allowance.claims = make(map[string]map[string]*roleHold)
	}
	e.allowance.claims[planClaim] = map[string]*roleHold{"规划": {slot: "planner", remaining: offer.Estimate}}
	if e.allowance.seats == nil {
		e.allowance.seats = make(map[*modelSeat]bool)
	}
	e.allowance.seats[offer.seat] = true
	e.planCancel = cancel
	e.setReservation(planClaim, offer.Estimate)
	return offer, result, nil
}

// A panic inside an adapter is an uncertain request. Settle the reservation
// exactly like a lost response, without exposing panic values to clients.
func (offer planOffer) request(ctx context.Context) (draft agent.GoalDraft, err error) {
	defer func() {
		if recover() != nil {
			draft = agent.GoalDraft{}
			err = errors.New("planning adapter failed")
		}
	}()
	return offer.client.Decompose(ctx, offer.brief)
}

func (e *Engine) DecomposeGoal(ctx context.Context, req PlanRequest) (PlanResult, error) {
	ctx, cancel := context.WithTimeout(ctx, agent.GoalTimeoutSeconds*time.Second)
	defer cancel()
	offer, result, err := e.startPlan(ctx, cancel, req)
	if err != nil || result.Replayed {
		return result, err
	}
	start := time.Now()
	draft, callErr := offer.request(ctx)
	steps := make([]GoalStep, len(draft.Steps))
	for i, s := range draft.Steps {
		steps[i] = GoalStep(s)
	}
	plan, invalid := normalizePlan(GoalRequest{Repo: req.Repo, Title: req.Title, Description: req.Description, Steps: steps})

	e.mu.Lock()
	defer e.mu.Unlock()
	p := &e.db.Plans[0]
	p.Call.Duration = time.Since(start).Milliseconds()
	p.Call.Usage = draft.Usage.Normalized()
	p.Call.Cost, p.Call.CacheReadUSD, p.Call.CacheWriteUSD = offer.role.charges(p.Call.Usage)
	p.Estimated = draft.Estimated
	// Only the gateway's definite pre-dispatch rejection can settle a
	// zero-usage plan for free. Keep the original estimate on its receipt.
	if p.Call.Usage == (agent.Usage{}) {
		if !draft.Estimated && draft.Usage == (agent.Usage{}) {
			switch agent.SDKRejection(callErr) {
			case agent.ErrSDKBindingMismatch:
				p.Rejection = planBinding
			case agent.ErrSDKRejected:
				p.Rejection = planRequestRejected
			case agent.ErrSDKUnavailable:
				p.Rejection = planUnavailable
			}
		}
		if p.Rejection == "" {
			p.Estimated, p.Call.Cost = true, p.Estimate
		}
	}
	p.Call.Status = "failed"
	if callErr == nil && invalid == nil && e.planStepsAllowedLocked(*p, offer.scope, plan.Steps) {
		p.Call.Status = "ok"
		p.Steps = plan.Steps
	}
	e.settleChargeLocked(planClaim, p.Repo, &p.Call, p.Estimate, now())
	e.releaseRoles(planClaim)
	e.releaseModelLocked(offer.seat)
	e.planCancel = nil
	if e.save() != nil {
		return PlanResult{}, errors.New("规划结果未能写入，调度已暂停。请核对服务商账单，切勿换键重复提交")
	}
	return e.planResult(*p, false)
}

// Only an explicit, durable pre-dispatch rejection can offer a fresh key.
// Older receipts and unrelated conflicts can share an error message.
type planNotStarted struct{ code planRejection }

func (e planNotStarted) Unwrap() error { return e.code.reason() }
func (e planNotStarted) Error() string {
	return e.Unwrap().Error() + "。目标拆解未计费，未创建任务，原请求不会重复调用"
}

// PlanRejectionCode is intentionally limited to the result of the exact
// submitted plan. An error cause from a provider or lookup is insufficient.
func PlanRejectionCode(err error) string {
	rejection, _ := err.(planNotStarted)
	return string(rejection.code)
}

func (e *Engine) planResult(p planReceipt, replayed bool) (PlanResult, error) {
	switch p.Call.Status {
	case "running":
		return PlanResult{}, errors.New("该规划正在生成，请稍后使用相同请求查询")
	case "ok":
		steps := slices.Clone(p.Steps)
		for i := range steps {
			steps[i].DependsOn = slices.Clone(steps[i].DependsOn)
		}
		return PlanResult{Steps: steps, Provider: p.Call.Provider, Model: p.Call.Model, Cost: p.Call.Cost, Estimated: p.Estimated, Replayed: replayed, Remaining: max(0, e.cfg.Daily-e.db.Today)}, nil
	default:
		if p.Call.Status == "failed" && !p.Estimated && p.Call.Cost == 0 && p.Call.Usage == (agent.Usage{}) {
			reason := p.Rejection.reason()
			if reason != nil && !p.Call.Estimated && p.Call.CacheReadUSD == 0 && p.Call.CacheWriteUSD == 0 {
				return PlanResult{}, planNotStarted{p.Rejection}
			}
			if reason == nil {
				// 1.87 saved a zero-usage, unestimated failure only for a
				// binding rejection. Leave the original record unchanged.
				reason = agent.ErrSDKBindingMismatch
			}
			return PlanResult{}, fmt.Errorf("%w。目标拆解未计费，未创建任务，原请求不会重复调用", reason)
		}
		basis := "按用量"
		if p.Estimated {
			basis = "按估算"
		}
		return PlanResult{}, fmt.Errorf("规划未返回可用结果，%s记录 $%.6f，未创建任务。请核对规划记录和账单，原请求不会重复调用", basis, p.Call.Cost)
	}
}
