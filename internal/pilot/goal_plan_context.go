package pilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/agent"
)

var errPlanIndex = errors.New("所选文件不可用，请核对仓库权限与当前知识索引后重新选择")

// Omission is the only way to request the original text-only protocol.
// An invalid selection must never degrade into a paid text-only request.
type planPaths []string
type planContextConfirm bool

func (p *planPaths) UnmarshalJSON(raw []byte) error {
	var paths []string
	if json.Unmarshal(raw, &paths) != nil || len(paths) == 0 || len(paths) > agent.MaxGoalIndexPaths || slices.Contains(paths, "") {
		return errPlanIndex
	}
	*p = paths
	return nil
}

func (c *planContextConfirm) UnmarshalJSON(raw []byte) error {
	var value *bool
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return errors.New("context_confirmed must be a boolean")
	}
	*c = planContextConfirm(*value)
	return nil
}

// PlanIndexPreview appears only on opt-in quotes. Neither the quote nor
// the user's selection is added to the stored receipt.
type PlanIndexPreview struct {
	ContextPaths []string  `json:"context_paths"`
	IndexedAt    time.Time `json:"indexed_at"`
	Truncated    bool      `json:"truncated"`
	PromptBytes  int       `json:"prompt_bytes"`
}

type planSelection struct {
	PlanInput
	scope string
}

func (s planSelection) requestDigest() string {
	if s.scope == "" {
		return digest(s.PlanInput)
	}
	// A refreshed index, a new process or a different price must not
	// require another payment to retrieve an already authorized draft.
	return digest([]any{"goal-plan-paths-v1", s.scope, s.PlanInput})
}

func planIndexTextAllowed(repo Repo, text string) bool {
	return !agent.SensitivePrompt(text) && !namesExcludedPath(repo, text)
}

// Caller holds Engine.mu. Check the current authorization even for lookup
// and replay. A paid draft may mention a selected path in its own prose.
func (e *Engine) selectPlanLocked(input PlanInput) (planSelection, error) {
	plain := agent.GoalBrief{Title: input.Title, Description: input.Description}
	if input.GoalBrief != plain {
		return planSelection{}, errPlanIndex // bypassed the explicit selection
	}
	// The selected model can check its own keys only. Screen all loaded
	// providers before admitting either kind of brief, including replay.
	if e.containsModelCredential(input.Title) || e.containsModelCredential(input.Description) {
		return planSelection{}, errors.New("请从目标名称和说明中移除敏感信息")
	}
	if input.ContextPaths == nil {
		return planSelection{PlanInput: input}, nil
	}
	if e.db.needsReview() {
		return planSelection{}, ErrRestoreRequired
	}
	repo, ok := e.cfg.repo(input.Repo)
	if !ok || e.disabled(input.Repo) || len(input.ContextPaths) > agent.MaxGoalIndexPaths ||
		!goalField(input.Title, 120, false) || !goalField(input.Description, 800, true) ||
		!planIndexTextAllowed(repo, input.Title) || !planIndexTextAllowed(repo, input.Description) {
		return planSelection{}, errPlanIndex
	}
	input.ContextPaths = slices.Clone(input.ContextPaths)
	brief, err := plain.WithIndexPaths(input.ContextPaths)
	if err != nil {
		return planSelection{}, errPlanIndex
	}
	for _, name := range input.ContextPaths {
		if !indexPath(name) || !validPathRule(name) || !allowed(repo, name) || attemptSensitive.MatchString(name) || e.containsModelCredential(name) {
			return planSelection{}, errPlanIndex
		}
	}
	slices.Sort(input.ContextPaths)
	input.GoalBrief = brief
	return planSelection{PlanInput: input, scope: indexScope(repo)}, nil
}

// Check the local index again at admission. No repository read is performed
// and the model receives only the exact, canonical list shown in the quote.
func (e *Engine) planIndexQuoteLocked(input planSelection, model goalModel) (*PlanIndexPreview, string, error) {
	index, ok := e.db.Knowledge[input.Repo]
	if !ok || index.Scope != input.scope || index.IndexedAt.IsZero() || !knowledgeSHA.MatchString(index.SHA) {
		return nil, "", errPlanIndex
	}
	for _, name := range input.ContextPaths {
		if _, ok := slices.BinarySearchFunc(index.Files, name, func(f IndexFile, name string) int {
			return strings.Compare(f.Path, name)
		}); !ok {
			return nil, "", errPlanIndex
		}
	}
	sizer, ok := model.(interface {
		GoalPromptBytes(agent.GoalBrief) (int, error)
	})
	if !ok {
		return nil, "", errors.New("该适配器不支持目标拆解时附加索引路径")
	}
	size, err := sizer.GoalPromptBytes(input.GoalBrief)
	if errors.Is(err, agent.ErrGoalPromptTooLarge) || size > agent.GoalContextKiB*1024 {
		return nil, "", fmt.Errorf("目标与所选路径转义后的提示超过 %d KiB，请缩短说明或减少路径", agent.GoalContextKiB)
	}
	if err != nil || size <= 0 {
		return nil, "", errors.New("请检查目标名称、说明与所选路径，移除敏感信息和控制字符")
	}
	return &PlanIndexPreview{ContextPaths: input.ContextPaths, IndexedAt: index.IndexedAt, Truncated: index.Truncated, PromptBytes: size}, index.SHA, nil
}

// Recheck the draft before saving it and on every replay. In particular,
// a newly configured provider key may match a previously ordinary string.
func (e *Engine) planStepsAllowedLocked(p planReceipt, scope string, steps []GoalStep) bool {
	if e.containsModelCredential(p.Call.Model) || e.containsModelCredential(p.Call.Provider) {
		return false
	}
	repo, ok := e.cfg.repo(p.Repo)
	if scope != "" && (!ok || e.disabled(p.Repo) || e.db.needsReview() || indexScope(repo) != scope) {
		return false
	}
	for _, step := range steps {
		for _, text := range [...]string{step.Title, step.Description, step.Milestone} {
			if e.containsModelCredential(text) || scope != "" && !planIndexTextAllowed(repo, text) {
				return false
			}
		}
	}
	return true
}
