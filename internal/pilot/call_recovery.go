package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// At most 64 workers, each with one built-in and six custom roles in the
// same wave. Primary and fallback calls for a role are strictly sequential.
const maxInflightCalls = 64 * 7

const interruptedCallPrefix = "进程中断，"
const adapterPanicPrefix = "模型适配器异常，"
const legacyLostResponsePrefix = "模型请求已发送但未能完整接收响应，"
const unconfirmedReply = "模型请求已发送，但无法确认响应完整有效"
const lostResponsePrefix = unconfirmedReply + "，"

func (t *Task) interruptedCall() bool {
	return len(t.Calls) > 0 && (strings.HasPrefix(t.Error, lostResponsePrefix) || strings.HasPrefix(t.Error, legacyLostResponsePrefix) ||
		t.Calls[len(t.Calls)-1].Estimated &&
			(strings.HasPrefix(t.Error, interruptedCallPrefix) || strings.HasPrefix(t.Error, adapterPanicPrefix)))
}

// A receipt authorizes no external action. It records one potentially billed
// generation, never a prompt, repository contents, credentials or a response.
// Freeze both the configured name and stable slot across online role edits.
type callIntent struct {
	TaskID         string    `json:"task_id"`
	Repo           string    `json:"repo"`
	Attempt        int       `json:"attempt"`
	AttemptStarted time.Time `json:"attempt_started_at"`
	Started        time.Time `json:"started_at"`
	Name           string    `json:"name"`
	Stage          string    `json:"stage"`
	Slot           string    `json:"slot"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	Fallback       bool      `json:"fallback,omitempty"`
	Estimate       float64   `json:"estimate_usd"`
	// A complete usage envelope may arrive before a trailing read error.
	// Hold only counters and cost until all parallel siblings have drained.
	// A crash before that barrier leaves the original durable intent.
	incomplete *CallRecord
}

func (c callIntent) validRole() bool {
	if c.Name == "" || len(c.Name) > 64 || !goalField(c.Name, 64, false) || c.Name != strings.TrimSpace(c.Name) ||
		c.Model == "" || len(c.Model) > 256 || !goalField(c.Model, 256, false) || c.Model != strings.TrimSpace(c.Model) ||
		!providerID.MatchString(c.Provider) || !validCost(c.Estimate) || c.Estimate <= 0 || c.Estimate > 1e9 {
		return false
	}
	if slot := fixedRoleSlots[c.Name]; slot != "" {
		return c.Slot == slot && (c.Stage == "code" && (slot == "main" || slot == "repair") ||
			c.Stage == "plan" && slot == "planner" || c.Stage == "review" && slot == "reviewer")
	}
	return !strings.EqualFold(c.Name, "主 Agent") && (c.Stage == "plan" || c.Stage == "review") &&
		strings.HasPrefix(c.Slot, "specialist:") && validateRoleSpend(map[string]float64{c.Slot: c.Estimate}) == nil
}

// The same attempt number may be reused after a graceful, unbilled
// interruption. Only examine calls from the current open attempt.
func (c callIntent) belongsTo(t *Task, a *AttemptRecord) bool {
	if t == nil || a == nil || t.Archived || t.Paused || a.Replay || a.Simulated || t.JournalDigest != "" || t.ApprovalID != "" ||
		t.ID != c.TaskID || t.Repo != c.Repo || c.Attempt != t.Attempt || c.Attempt != a.Attempt || !a.Started.Equal(c.AttemptStarted) ||
		c.Started.IsZero() || c.Started.Before(a.Started) || a.Calls < 0 || a.Calls > len(t.Calls) || !c.validRole() {
		return false
	}
	status := "running"
	if c.Stage == "review" {
		status = "reviewing"
	}
	if a.Status != status || t.Status != status && t.Status != "cancelled" {
		return false
	}
	primaryFailed := false
	for _, prior := range t.Calls[len(t.Calls)-a.Calls:] {
		if prior.Name != c.Name {
			continue
		}
		if primaryFailed || prior.Attempt != c.Attempt || prior.Stage != c.Stage || prior.Fallback || prior.Status != "failed" {
			return false
		}
		primaryFailed = true
	}
	return primaryFailed == c.Fallback
}

func (c callIntent) conflicts(pending []callIntent) bool {
	for _, other := range pending {
		if other.TaskID == c.TaskID && (other.Stage != c.Stage || c.Stage == "code" || c.Slot == other.Slot || strings.ToLower(c.Name) == strings.ToLower(other.Name)) {
			return true
		}
	}
	return false
}

// Called only after the model and role gates and after local client setup.
// Use the existing stage write as the write-ahead barrier. No provider call
// may start until the intent is durable and the scheduler lock is released.
func (e *Engine) beginCall(ctx context.Context, t Task, status, msg string, rec CallRecord, r role) (callIntent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var empty callIntent
	current, a := e.find(t.ID), e.openAttempt(t.ID)
	hold := e.allowance.claims[t.ID][rec.Name]
	_, pending := e.db.Pending[t.ID]
	if ctx.Err() != nil || current != nil && current.Status == "cancelled" {
		return empty, context.Canceled
	}
	if e.fault != nil || e.db.Mode != "live" || pending || hold == nil || rec.Name != r.name || a == nil || len(e.db.Inflight) >= maxInflightCalls {
		return empty, errors.New("模型调用缺少有效预留或存储不可用")
	}
	// A parallel sibling may have settled while the client was resolved.
	if err := e.issuePolicyLocked(t); err != nil {
		return empty, err
	}
	if err := e.repairPolicyLocked(t); err != nil {
		return empty, err
	}
	at := now()
	if err := e.checkCallBudgetLocked(t, r, at); err != nil {
		return empty, err
	}
	for _, other := range e.db.Inflight {
		if other.TaskID == t.ID && other.incomplete != nil {
			return empty, errModelReplyLost
		}
	}
	intent := callIntent{TaskID: t.ID, Repo: t.Repo, Attempt: rec.Attempt, AttemptStarted: a.Started, Started: e.chargeTime(at),
		Name: rec.Name, Slot: hold.slot, Stage: rec.Stage, Provider: rec.Provider, Model: rec.Model, Fallback: rec.Fallback, Estimate: r.callEstimate()}
	// A clock adjustment can occur after the worker claimed the attempt.
	if intent.Started.Before(a.Started) {
		intent.Started = a.Started
	}
	if !intent.belongsTo(current, a) || intent.conflicts(e.db.Inflight) {
		return empty, errors.New("模型调用与当前执行记录不匹配，已阻止重复调用")
	}
	e.db.Inflight = append(e.db.Inflight, intent)
	if err := e.stageLocked(ctx, t.ID, status, msg, nil, ""); err != nil {
		e.db.Inflight = e.db.Inflight[:len(e.db.Inflight)-1]
		if e.fault != nil {
			return empty, errors.New("无法保存模型调用登记，调度已暂停")
		}
		return empty, err
	}
	return intent, nil
}

// Backoff can outlast a sibling's settlement or a remote PR change. Recheck
// before the next send while retaining the original slot and durable intent.
func (e *Engine) recheckModelRetry(ctx context.Context, t Task, r role, intent callIntent) error {
	if t.repairCheck != nil {
		if err := e.confirmWaitedRepair(ctx, t); err != nil {
			return err
		}
	}
	if err := e.checkIssue(ctx, t); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	current := e.find(t.ID)
	if ctx.Err() != nil || current == nil || current.Status == "cancelled" || current.Attempt != intent.Attempt {
		return context.Canceled
	}
	if e.disabled(t.Repo) || e.hideTaskContent(current, nil) || e.db.Bindings[t.ID] != t.binding {
		return errRepairPolicy
	}
	if !slices.Contains(e.db.Inflight, intent) {
		return errors.New("限流等待期间模型调用登记已失效")
	}
	if err := e.issuePolicyLocked(t); err != nil {
		return err
	}
	for _, other := range e.db.Inflight {
		if other.TaskID == t.ID && other.incomplete != nil {
			return errModelReplyLost
		}
	}
	if err := e.repairPolicyLocked(t); err != nil {
		return err
	}
	return e.checkCallBudgetLocked(t, r, now())
}

// Keep uncertain responses registered until the worker can stop the attempt
// and settle all interrupted calls in the same durable write.
func (e *Engine) holdLostResponse(intent callIntent, rec CallRecord, cause error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.Index(e.db.Inflight, intent)
	if i < 0 {
		return errors.New("找不到待结算的模型调用")
	}
	if rec.Usage.Input == 0 || rec.Usage.Output == 0 && !agent.SDKMeteredUnknown(cause) {
		rec.Estimated = true
		rec.Cost = max(rec.Cost, intent.Estimate)
	}
	rec.Time = intent.Started
	e.db.Inflight[i].incomplete = &rec
	return errModelReplyLost
}

// Delete only this exact registration and record the settlement in the same
// state replacement. A failed write leaves either a settled record or the
// original intent on disk. The storage fault prevents all subsequent writes.
func (e *Engine) completeCall(intent callIntent, rec CallRecord, terminal bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.Index(e.db.Inflight, intent)
	if i < 0 {
		return errors.New("找不到待结算的模型调用")
	}
	e.db.Inflight = slices.Delete(e.db.Inflight, i, i+1)
	if terminal {
		t := e.find(intent.TaskID)
		if t.Attempt == rec.Attempt && (t.Status == "running" || t.Status == "reviewing") {
			t.ReviewStop = sdkSettledStop
		}
	}
	return e.recordCallLocked(intent.TaskID, rec, intent.Estimate)
}

// Shared by startup and offline backup verification. Do not require the old
// deployment or its current role names, neither is authoritative for pricing.
func (e *Engine) validateInflight() error {
	items := e.db.Inflight
	if len(items) == 0 {
		return nil
	}
	invalid := errors.New("inconsistent in-flight model call")
	if e.db.Schema < 4 || e.db.Mode != "live" || len(items) > maxInflightCalls {
		return invalid
	}
	tasks := make(map[string]*Task, len(e.db.Tasks))
	for _, t := range e.db.Tasks {
		tasks[t.ID] = t
	}
	active := make(map[string]bool)
	for i, c := range items {
		t := tasks[c.TaskID]
		active[c.TaskID] = true
		_, pending := e.db.Pending[c.TaskID]
		if len(active) > 64 || pending || !c.belongsTo(t, e.openAttempt(c.TaskID)) || c.conflicts(items[:i]) || !forge.ValidTarget(t.Repo, t.Base) {
			return invalid
		}
	}
	return nil
}

// Called once, before startup can requeue interrupted tasks. No intermediate
// save: the next atomic replacement contains every charge and no intents.
// If startup fails before it commits, the old snapshot is recovered afresh.
func (e *Engine) recoverCalls() {
	e.settleInterruptedCalls(nil, interruptedCallPrefix)
}

// Startup owns the whole registry. A live worker holds e.mu and owns only
// its task, after the wave has drained and released its reservations.
func (e *Engine) settleInterruptedCalls(worker *Task, prefix string) bool {
	if len(e.db.Inflight) == 0 {
		return false
	}
	tasks := e.db.Tasks
	if worker != nil {
		tasks = []*Task{worker}
	}
	groups := make(map[string][]callIntent)
	e.db.Inflight = slices.DeleteFunc(e.db.Inflight, func(c callIntent) bool {
		if worker != nil && c.TaskID != worker.ID {
			return false
		}
		groups[c.TaskID] = append(groups[c.TaskID], c)
		return true
	})
	for _, t := range tasks {
		items := groups[t.ID]
		if len(items) == 0 {
			continue
		}
		var total float64
		estimated := false
		for _, c := range items {
			rec := CallRecord{Estimated: true, Fallback: c.Fallback, Time: c.Started, Attempt: c.Attempt, Name: c.Name,
				Stage: c.Stage, Provider: c.Provider, Model: c.Model, Cost: c.Estimate, Status: "failed"}
			if c.incomplete != nil {
				rec = *c.incomplete
			}
			estimated = estimated || rec.Estimated
			e.appendCall(t, rec)
			total += rec.Cost
			if c.Started.UTC().Format(time.DateOnly) == e.db.Day {
				e.db.Spent += rec.Cost
				e.trackRepoSpend(c.Repo, rec.Cost)
				if e.db.RoleSpend == nil {
					e.db.RoleSpend = make(map[string]float64)
				}
				e.db.RoleSpend[c.Slot] += rec.Cost
			}
		}
		msg := fmt.Sprintf("%s%d 次模型调用的实际费用未知，按 $%.6f 估算。", prefix, len(items), total)
		failure := "模型调用结算前中断，费用按估算记录"
		if !estimated {
			msg = fmt.Sprintf("%s按已收到的用量计入 $%.6f。", prefix, total)
			failure = "模型响应未能确认，已保留返回的用量"
		}
		if t.Status == "cancelled" {
			t.move("cancelled", msg+"任务保持取消，请核对服务商账单。")
		} else {
			t.fail(msg + "已停止自动执行，请核对服务商账单后手动重试。")
		}
		a := e.openAttempt(t.ID)
		e.finishAttempt(t, nil, true)
		a.Failure = failure
	}
	return len(groups) != 0
}
