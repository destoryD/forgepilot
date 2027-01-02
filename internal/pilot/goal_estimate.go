package pilot

import "errors"

var (
	ErrGoalEstimateUnavailable = errors.New("请先修复数据存储")
	errGoalEstimateStale       = errors.New("目标内容、配置或试算结果已变化，请重新试算")
)

type GoalEstimateStep struct {
	Step int `json:"step"`
	TaskEstimate
}

type GoalEstimate struct {
	Mode       string             `json:"mode"`
	Day        string             `json:"day"`
	Base       string             `json:"base"`
	Remaining  int                `json:"remaining"`
	Existing   bool               `json:"existing"`
	AttemptUSD float64            `json:"attempt_usd"`
	Blocked    int                `json:"blocked"`
	PreviewID  string             `json:"preview_id"`
	Steps      []GoalEstimateStep `json:"steps"`
}

// EstimateGoal prices the first dispatch of each final, edited step. It
// neither advances the ledger day nor reserves money, workers or task slots.
func (e *Engine) EstimateGoal(actor AccessEntry, input GoalRequest, expectedBase string) (GoalEstimate, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, estimate, err := e.estimateGoalLocked(actor, input, expectedBase)
	return estimate, err
}

func (e *Engine) estimateGoalLocked(actor AccessEntry, input GoalRequest, expectedBase string) (preparedGoal, GoalEstimate, error) {
	a, ok := e.currentActorLocked(actor)
	if !ok {
		return preparedGoal{}, GoalEstimate{}, ErrAccountCredentials
	}
	if a.Role != "admin" && a.Role != "operator" || !actor.AllowsRepo(input.Repo) || !a.AllowsRepo(input.Repo) {
		return preparedGoal{}, GoalEstimate{}, ErrGoalQueueForbidden
	}
	p, err := e.prepareGoalLocked(input, expectedBase)
	if err != nil {
		return preparedGoal{}, GoalEstimate{}, err
	}
	day := e.accountingDay(now())
	out := GoalEstimate{
		Mode: e.db.Mode, Day: day, Base: p.goal.Base, Remaining: e.remainingTasksLocked(day),
		Existing: len(p.tasks) == 0, Steps: make([]GoalEstimateStep, len(p.tasks)),
	}
	if !out.Existing {
		prices := e.cfg.routeEstimates()
		var total costSum
		for i, task := range p.tasks {
			choice := prices.forTask(task, false)
			out.Steps[i] = GoalEstimateStep{Step: i + 1, TaskEstimate: choice}
			total.add(choice.AttemptUSD)
			if choice.Blocked {
				out.Blocked++
			}
		}
		out.AttemptUSD = total.value()
	}
	// Exclude remaining slots and unrelated state revisions. Admission
	// checks the actual quota under this same lock on confirmation.
	out.PreviewID = digest([]any{"goal.estimate", e.started, e.revision(), a.ID, a.sessionID, a.Role, a.Scope, a.Repositories,
		p.goal.GoalRequest, out.Base, day, out.Existing, out.Steps})
	return p, out, nil
}

// CreateEstimatedGoal rechecks the submitted quote before admitting new
// work. A retry of a committed goal still returns its original ID.
func (e *Engine) CreateEstimatedGoal(actor AccessEntry, input GoalRequest, expectedBase, previewID string) (string, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, estimate, err := e.estimateGoalLocked(actor, input, expectedBase)
	if err != nil {
		return "", false, err
	}
	if !accessDigest.MatchString(previewID) || !estimate.Existing && previewID != estimate.PreviewID {
		return "", false, errGoalEstimateStale
	}
	if estimate.Blocked > 0 {
		return "", false, errors.New("部分步骤的首轮预留超过模型路由上限，请调整后重新试算")
	}
	id, created, err := e.commitGoalLocked(p, estimate.Day)
	if err != nil && e.fault != nil {
		return "", false, ErrGoalEstimateUnavailable
	}
	return id, created, err
}
