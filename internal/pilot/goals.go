package pilot

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Numbered edges are local to one immutable plan. An API caller cannot
// reference another goal's tasks, alter their priority or supply a task ID.
const maxGoalSteps = 24

type GoalStep struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Milestone   string `json:"milestone,omitempty"`
	Priority    bool   `json:"priority,omitempty"`
	DependsOn   []int  `json:"depends_on,omitempty"` // one-based step numbers
}

type GoalRequest struct {
	Repo        string     `json:"repo"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Steps       []GoalStep `json:"steps"`
}

type Goal struct {
	GoalRequest
	ID      string    `json:"id"`
	Base    string    `json:"base"`
	Created time.Time `json:"created_at"`
}

func goalField(s string, limit int, multi bool) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(multi && (r == '\n' || r == '\r' || r == '\t')) {
			return false
		}
	}
	return true
}

func normalizePlan(p GoalRequest) (GoalRequest, error) {
	p.Repo, p.Title, p.Description = strings.TrimSpace(p.Repo), strings.TrimSpace(p.Title), strings.TrimSpace(p.Description)
	if p.Title == "" || !goalField(p.Title, 120, false) || !goalField(p.Description, 800, true) {
		return p, errors.New("目标名称限 1–120 个字符，目标说明最多 800 个字符")
	}
	if len(p.Steps) < 1 || len(p.Steps) > maxGoalSteps {
		return p, fmt.Errorf("每个目标需要 1–%d 个任务", maxGoalSteps)
	}
	p.Steps = slices.Clone(p.Steps)
	seen := map[string]bool{}
	for i := range p.Steps {
		s := &p.Steps[i]
		s.Title, s.Description, s.Milestone = strings.TrimSpace(s.Title), strings.TrimSpace(s.Description), strings.TrimSpace(s.Milestone)
		if s.Title == "" || !goalField(s.Title, 140, false) || !goalField(s.Description, 700, true) || !goalField(s.Milestone, 40, false) {
			return p, fmt.Errorf("任务 %d 名称限 1–140 个字符，描述最多 700 个字符，里程碑最多 40 个字符", i+1)
		}
		name := strings.ToLower(s.Title)
		if seen[name] {
			return p, fmt.Errorf("任务 %d 与其他任务重名", i+1)
		}
		seen[name] = true
		if len(s.DependsOn) >= len(p.Steps) {
			return p, fmt.Errorf("任务 %d 的依赖数量无效", i+1)
		}
		s.DependsOn = slices.Clone(s.DependsOn)
		slices.Sort(s.DependsOn)
		for j, n := range s.DependsOn {
			if n < 1 || n > len(p.Steps) || n == i+1 || (j > 0 && s.DependsOn[j-1] == n) {
				return p, fmt.Errorf("任务 %d 存在无效、重复或指向自身的依赖", i+1)
			}
		}
	}
	// A submitted plan can reference later steps too. Bound recursion by
	// maxGoalSteps, and reject cycles before any task exists.
	color := make([]uint8, len(p.Steps))
	var visit func(int) bool
	visit = func(i int) bool {
		if color[i] != 0 {
			return color[i] == 2
		}
		color[i] = 1
		for _, parent := range p.Steps[i].DependsOn {
			if !visit(parent - 1) {
				return false
			}
		}
		color[i] = 2
		return true
	}
	for i := range p.Steps {
		if !visit(i) {
			return p, errors.New("目标中存在循环依赖，请调整前置任务")
		}
	}
	return p, nil
}

func goalID(p GoalRequest, base string) string { return digest([]any{"goal", base, p})[:16] }
func (g Goal) key(i int) string                { return digest([]any{"goal-task", g.ID, i}) }
func (g Goal) taskID(i int) string             { return g.key(i)[:16] }
func (g Goal) dependencies(i int) []string {
	var ids []string
	for _, n := range g.Steps[i].DependsOn {
		ids = append(ids, g.taskID(n-1))
	}
	return ids
}
func (g Goal) instruction(i int) string {
	s := g.Steps[i]
	lines := []string{"长期目标 · " + g.Title}
	if g.Description != "" {
		lines = append(lines, g.Description)
	}
	if s.Milestone != "" {
		lines = append(lines, "里程碑 · "+s.Milestone)
	}
	lines = append(lines, fmt.Sprintf("本次只完成任务 %d/%d · %s", i+1, len(g.Steps), s.Title))
	if s.Description != "" {
		lines = append(lines, s.Description)
	}
	return strings.Join(lines, "\n")
}

// CreateGoal uses the repository's current base for legacy submissions.
func (e *Engine) CreateGoal(input GoalRequest) (id string, created bool, err error) {
	return e.CreateGoalAtBase(input, "")
}

// CreateGoalAtBase checks the optional branch confirmation before replay or
// admission, under the same lock as claim. The confirmation is not plan data.
func (e *Engine) CreateGoalAtBase(input GoalRequest, expectedBase string) (id string, created bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.prepareGoalLocked(input, expectedBase)
	if err != nil {
		return "", false, err
	}
	return e.commitGoalLocked(p, "")
}

// Keep the canonical step order separate from worker priority. A replay has
// no new tasks, regardless of how much of the original goal has finished.
type preparedGoal struct {
	goal  Goal
	tasks []*Task
}

func (e *Engine) prepareGoalLocked(input GoalRequest, expectedBase string) (preparedGoal, error) {
	plan, err := normalizePlan(input)
	if err != nil {
		return preparedGoal{}, err
	}
	if e.fault != nil {
		return preparedGoal{}, ErrGoalEstimateUnavailable
	}
	r, ok := e.cfg.repo(plan.Repo)
	if !ok || e.disabled(plan.Repo) {
		return preparedGoal{}, errors.New("请选择已启用的仓库")
	}
	if expectedBase != "" && expectedBase != r.Base {
		return preparedGoal{}, errors.New("仓库的基准分支已变更，请重新核对后再创建目标")
	}
	g := Goal{GoalRequest: plan, Base: r.Base, ID: goalID(plan, r.Base), Created: now()}
	if len(r.ExcludePaths) > 0 {
		for i := range g.Steps {
			if namesExcludedPath(r, g.instruction(i)) {
				return preparedGoal{}, errTaskPathScope
			}
		}
	}
	for _, old := range e.db.Goals {
		if old.ID == g.ID {
			return preparedGoal{goal: g}, nil
		}
		if old.Repo == g.Repo && old.Base == g.Base && strings.EqualFold(old.Title, g.Title) {
			return preparedGoal{}, errors.New("当前仓库和基准分支已存在同名目标，请使用其他名称")
		}
	}
	// Index at most 24 new IDs instead of copying the entire existing queue.
	used := make(map[string]bool, len(plan.Steps))
	steps := make([]*Task, len(plan.Steps))
	for i, s := range plan.Steps {
		taskID := g.taskID(i)
		if used[taskID] {
			return preparedGoal{}, errors.New("任务编号冲突，未创建任何任务")
		}
		used[taskID] = true
		steps[i] = &Task{
			ID: taskID, Key: g.key(i), GoalID: g.ID, DependsOn: g.dependencies(i),
			Title: s.Title, Description: g.instruction(i), Repo: r.Name, Base: r.Base, Source: "goal",
			Max: e.cfg.Retries + 1, Created: g.Created, Branch: e.cfg.Workflow.branch(taskID), Prioritized: s.Priority,
		}
	}
	for _, t := range e.db.Tasks {
		if used[t.ID] {
			return preparedGoal{}, errors.New("任务编号冲突，未创建任何任务")
		}
	}
	return preparedGoal{goal: g, tasks: steps}, nil
}

func (e *Engine) commitGoalLocked(p preparedGoal, quotedDay string) (string, bool, error) {
	g, steps := p.goal, p.tasks
	if len(steps) == 0 {
		return g.ID, false, nil
	}
	e.day()
	if quotedDay != "" && quotedDay != e.db.Day {
		return "", false, errGoalEstimateStale
	}
	if e.db.Today > e.cfg.Daily-len(steps) {
		return "", false, errors.New("今日剩余额度不足，未创建任何任务")
	}
	normal := make([]*Task, 0, len(e.db.Tasks)+len(steps))
	var priority []*Task
	// The worker claims from the tail. Preserve plan order within both queues.
	for i, t := range slices.Backward(steps) {
		t.move("queued", fmt.Sprintf("长期目标 · 第 %d 项已加入队列", i+1))
		if t.Prioritized {
			priority = append(priority, t)
		} else {
			normal = append(normal, t)
		}
	}
	priorTasks, priorGoals := e.db.Tasks, e.db.Goals
	e.db.Tasks = append(append(normal, priorTasks...), priority...)
	e.db.Goals = append([]Goal{g}, priorGoals...)
	e.db.Today += len(steps)
	if err := e.save(); err != nil {
		e.db.Tasks, e.db.Goals = priorTasks, priorGoals
		e.db.Today -= len(steps)
		return "", false, errors.New("目标写入失败，调度已暂停，请检查存储后重新加载")
	}
	e.goalSteps[g.ID] = steps
	for _, t := range steps {
		e.goalTasks[t.ID] = t
	}
	return g.ID, true, nil
}

func (e *Engine) goalDone(t *Task) bool {
	return t.Status == "merged" || e.db.Mode == "demo" && t.Status == "pr_open"
}

func (e *Engine) dependenciesMet(t *Task) bool {
	for _, id := range t.DependsOn {
		parent := e.goalTasks[id]
		if parent == nil || t.GoalID == "" || parent.GoalID != t.GoalID || !e.goalDone(parent) {
			return false
		}
	}
	return true
}

// Validate the persisted second representation (task IDs) against the plan.
// A missing dependency must never become runnable after restoring a backup.
func (e *Engine) validateGoals() error {
	index := map[string]*Task{}
	for _, t := range e.db.Tasks {
		if t.GoalID != "" {
			if t.Source != "goal" {
				return errors.New("invalid goal task source")
			}
			index[t.ID] = t
		} else if t.Source == "goal" || len(t.DependsOn) != 0 {
			return errors.New("orphaned goal task")
		}
	}
	e.goalTasks = index
	ordered := make(map[string][]*Task, len(e.db.Goals))
	expected := map[string]bool{}
	for _, g := range e.db.Goals {
		plan, err := normalizePlan(g.GoalRequest)
		if err != nil || g.Created.IsZero() || g.Base == "" || g.Repo == "" || goalID(plan, g.Base) != g.ID || goalID(g.GoalRequest, g.Base) != g.ID {
			return errors.New("invalid goal plan")
		}
		steps := make([]*Task, len(g.Steps))
		for i, s := range g.Steps {
			id := g.taskID(i)
			t := index[id]
			if t == nil || expected[id] || t.GoalID != g.ID || t.Key != g.key(i) || t.Repo != g.Repo || t.Base != g.Base || t.Title != s.Title || t.Description != g.instruction(i) || !slices.Equal(t.DependsOn, g.dependencies(i)) {
				return errors.New("missing or inconsistent goal task")
			}
			if !e.dependenciesMet(t) && (t.Status != "queued" && t.Status != "cancelled" || t.Attempt > 0) {
				return errors.New("goal task executed before dependencies")
			}
			expected[id] = true
			steps[i] = t
		}
		ordered[g.ID] = steps
	}
	if len(expected) != len(index) {
		return errors.New("unreferenced goal task")
	}
	e.goalSteps = ordered
	return nil
}
