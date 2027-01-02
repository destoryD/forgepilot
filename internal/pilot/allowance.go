package pilot

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"forgepilot/internal/agent"
)

// Role slots are stable across renames, price edits, endpoint changes and
// failover. Their fixed cardinality bounds the daily ledger even when an
// administrator repeatedly replaces profiles. Custom slots are 1-based.
var fixedRoleSlots = map[string]string{
	"主 Agent": "main", "规划": "planner", "返修": "repair", "审查": "reviewer",
}

func (c Config) roleSlot(name string) string {
	if key := fixedRoleSlots[name]; key != "" {
		return key
	}
	for i, item := range c.team().Specialists {
		if item.Name == name {
			return fmt.Sprintf("specialist:%d", i+1)
		}
	}
	return ""
}

func validateRoleSpend(spend map[string]float64) error {
	const prefix = "specialist:"
	var total float64
	for slot, cost := range spend {
		switch slot {
		case "main", "planner", "repair", "reviewer":
		default:
			if len(slot) != len(prefix)+1 || slot[:len(prefix)] != prefix || slot[len(prefix)] < '1' || slot[len(prefix)] > '6' {
				return errors.New("invalid role spend slot")
			}
		}
		total += cost
		if cost < 0 || math.IsNaN(total) || math.IsInf(total, 0) {
			return errors.New("invalid role spend")
		}
	}
	return nil
}

// Use the same paths, conditions and price resolution as execution. Include
// the fallback estimate once at dispatch, even when the main request succeeds.
func (c Config) orderedRoles(repair bool) []role {
	path := c.route(repair)
	roles := make([]role, 1, 1+len(path.before)+len(path.after))
	roles[0] = path.writer
	roles = append(roles, path.before...)
	return append(roles, path.after...)
}

func (team AgentTeam) specialist(name string) (int, *Specialist) {
	for i := range team.Specialists {
		if team.Specialists[i].Name == name {
			return i, &team.Specialists[i]
		}
	}
	return -1, nil
}

func (c Config) attemptRoles(repo, source string, repair bool) []role {
	roles := c.orderedRoles(repair)
	active := roles[:0]
	for _, r := range roles {
		if _, s := c.team().specialist(r.name); s == nil || s.applies(repo, source, repair) {
			active = append(active, r)
		}
	}
	return active
}

func (c Config) chargeableRoles(t *Task) []role {
	roles := c.attemptRoles(t.Repo, t.Source, t.Feedback != "")
	if t.ReviewSource == 0 && t.reviewDraft == nil {
		return roles
	}
	active := roles[:0]
	for _, r := range roles {
		if r.stage == "review" {
			active = append(active, r)
		}
	}
	return active
}

func (c Config) validateAllowances() error {
	if c.ModelConcurrency < 0 || c.ModelConcurrency > 64 {
		return errors.New("单模型并发数必须为 0–64")
	}
	if c.Mode != "live" {
		return nil
	}
	for index := 0; index <= len(c.ModelRoutes); index++ {
		if err := c.withModelRoute(index).validateRoleBudgets(); err != nil {
			if index == 0 {
				return err
			}
			return fmt.Errorf("模型路由 %d · %w", index, err)
		}
	}
	return nil
}
func (c Config) validateRoleBudgets() error {
	// Validate each enabled profile even if it applies to just one source.
	path := c.route(false)
	roles := append([]role{path.writer, c.route(true).writer}, path.before...)
	for _, r := range append(roles, path.after...) {
		required := r.estimate()
		if r.profile.AttemptUSD > 0 && exceedsCostCeiling(required, r.profile.AttemptUSD) ||
			r.profile.DailyUSD > 0 && exceedsCostCeiling(required, r.profile.DailyUSD) {
			return fmt.Errorf("%s 的单次或每日预算不足以覆盖主备模型预留额，至少需要 $%g", r.name, required)
		}
	}
	return nil
}

type roleHold struct {
	slot               string
	order              int
	remaining, charged float64
	firstPaidDay       string
}

// A budget gate does not supply new instructions to a repair writer.
// The route ceiling additionally requires a manual retry.
type callBudgetError string

func (e callBudgetError) Error() string { return string(e) }

const errRouteCap callBudgetError = "本轮已结算费用与剩余预留超出模型路由上限，已停止新的模型调用，请核对后手动重试"

var errModelSeatTimeout = errors.New("等待模型并发名额超时")

// Match both checks at dispatch. Existing callers can copy the original
// sequential quote as their cap, even if the compensated sum is higher.
// Keep concurrent calls reserved until they settle.
func (e *Engine) exceedsRouteCap(t Task) bool {
	if t.routeCap == 0 {
		return false
	}
	var costs [10]float64
	projected := costs[:0]
	var sequential float64
	for _, role := range t.dispatch.chargeableRoles(&t) {
		hold := e.allowance.claims[t.ID][role.name]
		if hold == nil {
			return true
		}
		amount := hold.charged + hold.remaining
		sequential += amount
		projected = append(projected, amount)
	}
	return sequential > t.routeCap && exceedsCostCeiling(sumCosts(projected), t.routeCap)
}

type modelSeat struct {
	slot, provider, model string
	roleLimit, modelLimit int
}

// All fields are protected by Engine.mu. Claims last until work finishes;
// seats last only for a single provider call. Neither survives a restart.
type allowanceState struct {
	claims  map[string]map[string]*roleHold
	totals  map[string]float64
	seats   map[*modelSeat]bool
	changed chan struct{}
}

// A map has no fixed iteration order. Sum the small, nonnegative sets of
// costs in a stable order with compensation so repeated reads agree.
func sumCosts(costs []float64) float64 {
	slices.Sort(costs)
	var sum costSum
	for _, cost := range costs {
		sum.add(cost)
	}
	return sum.value()
}

// A sum of individually rounded prices may land just above an exact
// decimal limit. Use the same two representable increments for the daily
// budget, the route quote and the worker's remaining reservations.
func exceedsCostCeiling(total, limit float64) bool {
	return total > math.Nextafter(math.Nextafter(limit, math.Inf(1)), math.Inf(1))
}

// Never admit another paid call when the day's budget is committed.
func canReserveDaily(committed, additional, limit float64) bool {
	return committed < limit && !exceedsCostCeiling(committed+additional, limit)
}

// Older deployments have only a global counter. Attribute the unknown share
// conservatively to each admission check until the next UTC rollover.
func (e *Engine) unattributedSpend() float64 {
	var amounts [10]float64
	costs := amounts[:0]
	for _, amount := range e.db.RoleSpend {
		costs = append(costs, amount)
	}
	unknown := e.db.Spent - sumCosts(costs)
	if unknown < 1e-12*max(1, e.db.Spent) {
		return 0
	}
	return unknown
}

func (e *Engine) roleReserved(slot string) (float64, bool) {
	var amounts [64]float64
	costs := amounts[:0]
	for _, claim := range e.allowance.claims {
		for _, hold := range claim {
			if hold.slot == slot {
				costs = append(costs, hold.remaining)
			}
		}
	}
	return sumCosts(costs), len(costs) > 0
}

func (e *Engine) dailyCommitted(slot string) float64 {
	reserved, _ := e.roleReserved(slot)
	return e.db.RoleSpend[slot] + e.unattributedSpend() + reserved
}

// After the per-task gates, chargeableRoles depends on the effective route,
// repository policy, source, repair path and review-only selection. A result is valid
// for one scan under the engine mutex, before any reservation is committed.
type roleDispatch struct {
	repo, source   string
	route          int
	repair, review bool
}

func (t *Task) roleDispatch(route int) roleDispatch {
	return roleDispatch{t.Repo, t.Source, route, t.Feedback != "", t.ReviewSource != 0 || t.reviewDraft != nil}
}

// Called under the claim lock after the global and repository gates. Only
// an actual daily rejection returns a slot reusable for other candidates.
func (e *Engine) reserveRoles(t *Task, cfg Config) (bool, string) {
	if cfg.Mode != "live" {
		return true, ""
	}
	if e.allowance.claims[t.ID] != nil {
		return false, ""
	}
	claim, slot := e.roleReservation(t, cfg)
	if claim == nil {
		return false, slot
	}
	if e.allowance.claims == nil {
		e.allowance.claims = make(map[string]map[string]*roleHold)
	}
	e.allowance.claims[t.ID] = claim
	return true, ""
}

// Build a complete candidate under the engine lock. Checking a route must
// never claim any budget. Return the first daily limit only when that is
// the reason for rejection. Invalid roles and per-attempt limits differ.
func (e *Engine) roleReservation(t *Task, cfg Config) (map[string]*roleHold, string) {
	claim := map[string]*roleHold{}
	for i, r := range cfg.chargeableRoles(t) {
		hold := &roleHold{slot: cfg.roleSlot(r.name), order: i, remaining: r.estimate()}
		if hold.slot == "" {
			return nil, ""
		}
		if cap := r.profile.DailyUSD; cap > 0 && !canReserveDaily(e.dailyCommitted(hold.slot), hold.remaining, cap) {
			return nil, hold.slot
		}
		if cap := r.profile.AttemptUSD; cap > 0 && exceedsCostCeiling(hold.remaining, cap) {
			return nil, ""
		}
		claim[r.name] = hold
	}
	return claim, ""
}

func (e *Engine) releaseRoles(id string) {
	delete(e.allowance.claims, id)
	e.setReservation(id, 0)
}

// Sum in the original quote order, including after partial settlement.
// A task has one writer, a planner, a reviewer and up to six specialists.
func reservedForTask(claim map[string]*roleHold) float64 {
	var ordered [9]float64
	for _, hold := range claim {
		ordered[hold.order] = hold.remaining
	}
	var total float64
	for _, amount := range ordered {
		total += amount
	}
	return total
}

// Use the same accepted amount as the repository, including a quote rounded
// to its cap. Re-summing the raw role prices can inflate that quote. Rebuild
// from active totals so release errors cannot accumulate across UTC rollover.
func (e *Engine) setReservation(id string, amount float64) {
	if amount == 0 {
		delete(e.allowance.totals, id)
	} else {
		if e.allowance.totals == nil {
			e.allowance.totals = make(map[string]float64)
		}
		e.allowance.totals[id] = amount
	}
	var amounts [64]float64
	costs := amounts[:0]
	for _, reserved := range e.allowance.totals {
		costs = append(costs, reserved)
	}
	e.reserved = sumCosts(costs)
}

// Normal settlement takes one instant for the receipt and all three daily
// ledgers. Crash recovery instead charges the durable start date.
func (e *Engine) settleChargeLocked(id, repo string, rec *CallRecord, estimate float64, at time.Time) float64 {
	e.dayAt(at)
	rec.Time = e.chargeTime(at)
	e.bookSpend(repo, rec.Cost)
	return e.settleRole(id, *rec, estimate)
}

// A successful primary releases its unused fallback.
func (e *Engine) settleRole(id string, rec CallRecord, estimate float64) float64 {
	if rec.Status == "simulated" {
		return 0
	}
	hold := e.allowance.claims[id][rec.Name]
	if hold == nil {
		return estimate
	}
	release := min(estimate, hold.remaining)
	if rec.Status == "ok" || rec.Fallback {
		release = hold.remaining
	}
	hold.remaining -= release
	if rec.Cost > 0 && hold.charged == 0 {
		hold.firstPaidDay = e.db.Day
	}
	hold.charged += rec.Cost
	e.bookRoleSpend(hold.slot, rec.Cost)
	return release
}

func tighterCap(a, b int) int {
	if a == 0 {
		return b
	}
	if b == 0 {
		return a
	}
	return min(a, b)
}

// Acquire both dimensions in one critical section. No goroutine can hold
// one slot while blocking for another, including during provider failover.
func (a *allowanceState) available(want *modelSeat) bool {
	roleLimit, modelLimit := want.roleLimit, want.modelLimit
	byRole, byModel := 0, 0
	for seat := range a.seats {
		if seat.slot == want.slot {
			byRole++
			roleLimit = tighterCap(roleLimit, seat.roleLimit)
		}
		if seat.provider == want.provider && seat.model == want.model {
			byModel++
			modelLimit = tighterCap(modelLimit, seat.modelLimit)
		}
	}
	return (roleLimit == 0 || byRole < roleLimit) && (modelLimit == 0 || byModel < modelLimit)
}

func (e *Engine) releaseModel(seat *modelSeat) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseModelLocked(seat)
}

func (e *Engine) releaseModelLocked(seat *modelSeat) {
	if !e.allowance.seats[seat] {
		return
	}
	delete(e.allowance.seats, seat)
	if e.allowance.changed != nil {
		close(e.allowance.changed)
		e.allowance.changed = nil
	}
}

func (e *Engine) acquireModel(ctx context.Context, t Task, r role) (func(), error) {
	return e.waitModel(ctx, t, r, e.modelSeatWait)
}

// The call is already included in the outstanding holds. A small fallback
// can round away from its primary, so retain the call estimate as a floor.
func (e *Engine) fitsDailyCall(t Task, spent, reserved, estimate, limit float64) bool {
	if canReserveDaily(spent, max(reserved, estimate), limit) {
		return true
	}
	// Splitting an accepted sequential quote into a compensated ledger
	// and a shrinking tail can change its last few bits. Check the original
	// reservation as a unit only if every role stayed within its quote and
	// all of this attempt's charges belong to the current accounting day.
	held := e.allowance.totals[t.ID]
	if spent >= limit || t.reservation <= 0 || held < estimate || held > reserved || held > t.reservation {
		return false
	}
	// Allow at most one step per role for the two different summation
	// orders, plus the ordinary cap boundary. A partial balance cannot
	// stand in for the dispatch quote.
	upper := t.reservation
	var paid costSum
	for _, role := range t.dispatch.chargeableRoles(&t) {
		h := e.allowance.claims[t.ID][role.name]
		if h == nil || h.charged > 0 && h.firstPaidDay != e.db.Day || h.charged+h.remaining > role.estimate() {
			return false
		}
		paid.add(h.charged)
		upper = math.Nextafter(upper, math.Inf(1))
	}
	own := paid.value()
	if own <= 0 || own > spent || own+held <= t.reservation || exceedsCostCeiling(own+held, upper) {
		return false
	}
	return canReserveDaily((spent-own)+(reserved-held), t.reservation, limit)
}

// A seat may be granted before another worker reports an overage. Recheck
// under the same lock as the durable call registration, including on failover.
func (e *Engine) checkCallBudgetLocked(t Task, r role, at time.Time) error {
	cfg, estimate := t.dispatch, r.callEstimate()
	e.dayAt(at)
	hold := e.allowance.claims[t.ID][r.name]
	if e.fault != nil || hold == nil || hold.slot != cfg.roleSlot(r.name) {
		return errors.New("模型调用缺少有效预留或存储不可用")
	}
	if e.exceedsRouteCap(t) {
		return errRouteCap
	}
	if err := e.githubLimit(); err != nil {
		return err
	}
	// A model can report more than was reserved. Check the latest
	// settlements after every slot wait, including before a fallback.
	if !e.fitsDailyCall(t, e.db.Spent, e.reserved, estimate, cfg.Budget) {
		return callBudgetError("已结算与预留费用超出全局每日预算，停止本轮模型调用")
	}
	if repo, ok := cfg.repo(t.Repo); ok && repo.DailyUSD > 0 {
		load := e.currentRepoLoad()[t.Repo]
		if !e.fitsDailyCall(t, load.Spent, load.Reserved, estimate, repo.DailyUSD) {
			return callBudgetError("已结算与预留费用超出仓库每日预算，停止本轮模型调用")
		}
	}
	// The primary can report more than its estimate. In that case a
	// backup request must still fit the role's daily and attempt caps.
	if limit := r.profile.AttemptUSD; limit > 0 && (hold.charged >= limit || exceedsCostCeiling(hold.charged+estimate, limit)) {
		return callBudgetError(r.name + " 的费用已超出单次或每日预算")
	}
	if limit := r.profile.DailyUSD; limit > 0 {
		// A very small fallback estimate can round away when added to a
		// fully spent cap. Check paid costs separately from active holds.
		paid := e.db.RoleSpend[hold.slot] + e.unattributedSpend()
		reserved, _ := e.roleReserved(hold.slot)
		if !canReserveDaily(paid, max(reserved, estimate), limit) {
			return callBudgetError(r.name + " 的费用已超出单次或每日预算")
		}
	}
	return nil
}

func (e *Engine) waitModel(ctx context.Context, t Task, r role, limit time.Duration) (func(), error) {
	cfg := t.dispatch
	seat := &modelSeat{
		slot: cfg.roleSlot(r.name), provider: r.profile.Provider,
		model:     agent.ModelID(cfg.protocol(r.profile.Provider), r.profile.Model),
		roleLimit: r.profile.Concurrency, modelLimit: cfg.ModelConcurrency,
	}
	deadline := time.Now().Add(limit)
	waited := false
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		e.mu.Lock()
		if err := ctx.Err(); err != nil {
			e.mu.Unlock()
			return nil, err
		}
		if !time.Now().Before(deadline) {
			e.mu.Unlock()
			return nil, fmt.Errorf("%s %w", r.name, errModelSeatTimeout)
		}
		if err := e.checkCallBudgetLocked(t, r, now()); err != nil {
			e.mu.Unlock()
			return nil, err
		}
		a := &e.allowance
		if a.available(seat) {
			if a.seats == nil {
				a.seats = make(map[*modelSeat]bool)
			}
			a.seats[seat] = true
			e.mu.Unlock()
			if waited && t.repairCheck != nil {
				if err := e.confirmWaitedRepair(ctx, t); err != nil {
					e.releaseModel(seat)
					return nil, err
				}
			}
			return func() { e.releaseModel(seat) }, nil
		}
		if a.changed == nil {
			a.changed = make(chan struct{})
		}
		wake := a.changed
		waited = true
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, fmt.Errorf("%s %w", r.name, errModelSeatTimeout)
		case <-wake:
		}
	}
}
