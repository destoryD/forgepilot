package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// An omitted list is unrestricted, including for legacy tasks. A supplied
// list must be nonempty. Never silently turn an invalid restriction off.
type SpecialistSources []string

func (sources SpecialistSources) valid() bool {
	if sources == nil {
		return true
	}
	if len(sources) == 0 || len(sources) > len(modelSources) {
		return false
	}
	for i, source := range sources {
		if !slices.Contains(modelSources, source) || slices.Contains(sources[:i], source) {
			return false
		}
	}
	return true
}

func (sources *SpecialistSources) UnmarshalJSON(raw []byte) error {
	var list []string
	if json.Unmarshal(raw, &list) != nil || list == nil || !SpecialistSources(list).valid() {
		return errors.New("子 Agent 的任务来源必须为非空、不重复的有效来源列表")
	}
	*sources = list
	return nil
}

func (sources SpecialistSources) covers(child SpecialistSources) bool {
	return coversSelection(sources, child)
}

// Validate the shape even on inactive settings revisions. Membership in
// the current deployment is checked only on activation in validateAgents.
type SpecialistRepositories []string

func (repos SpecialistRepositories) valid() bool {
	if repos == nil {
		return true
	}
	if len(repos) == 0 || len(repos) > 256 {
		return false
	}
	seen := make(map[string]bool, len(repos))
	for _, repo := range repos {
		key := strings.ToLower(repo)
		if !forge.ValidTarget(repo, "main") || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func (repos *SpecialistRepositories) UnmarshalJSON(raw []byte) error {
	var list []string
	if json.Unmarshal(raw, &list) != nil || list == nil || !SpecialistRepositories(list).valid() {
		return errors.New("子 Agent 需指定 1–256 个不重复的有效仓库")
	}
	*repos = list
	return nil
}

// Selecting every present value still excludes values added in the future.
func coversSelection(parent, child []string) bool {
	if parent == nil {
		return true
	}
	if child == nil {
		return false
	}
	for _, name := range child {
		if !slices.Contains(parent, name) {
			return false
		}
	}
	return true
}

func (s Specialist) scoped() bool {
	return s.Repositories != nil || s.Sources != nil
}

func (s Specialist) appliesWhen(repair bool) bool {
	return s.When == "" || s.When == "first" && !repair || s.When == "repair" && repair
}

func (s Specialist) applies(repo, source string, repair bool) bool {
	return (s.Repositories == nil || slices.Contains(s.Repositories, repo)) &&
		(s.Sources == nil || slices.Contains(s.Sources, source)) &&
		s.appliesWhen(repair)
}

// Nil keeps the original behaviour. An explicitly empty list turns off
// direct planning input and must survive settings and template round trips.
type AdviceSources []string

func (names AdviceSources) valid() bool {
	if len(names) > 7 {
		return false
	}
	for i, name := range names {
		if !validSpecialistName(name) || slices.Contains(names[:i], name) {
			return false
		}
	}
	return true
}

func (names *AdviceSources) UnmarshalJSON(raw []byte) error {
	var list []string
	if json.Unmarshal(raw, &list) != nil || list == nil || !AdviceSources(list).valid() {
		return errors.New("规划建议来源必须是最多含 7 个不重复角色名的数组")
	}
	*names = list
	return nil
}

func (team AgentTeam) adviceFrom(name string) AdviceSources {
	for _, s := range team.Specialists {
		if s.Name == name {
			return s.AdviceFrom
		}
	}
	return nil
}

func (names AdviceSources) includes(name string) bool {
	return names == nil || slices.Contains(names, name)
}

// Requiring every edge to point to a previous node makes cycles impossible.
// A condition on an upstream node must cover every run of its dependent.
func validateOrchestration(team AgentTeam) error {
	previous := map[string]Specialist{
		"规划": {Stage: "plan", OptionalAgent: team.Planner},
		"审查": {Stage: "review", OptionalAgent: OptionalAgent{Enabled: true}},
	}
	// Review always follows the entire planning stage, even when the
	// corresponding editor cards have been interleaved.
	plans := map[string]Specialist{"规划": previous["规划"]}
	used := map[string]bool{"主 agent": true, "审查": true, "规划": true, "返修": true}
	for _, s := range team.Specialists {
		key := strings.ToLower(s.Name)
		if !validSpecialistName(s.Name) || used[key] {
			return errors.New("自定义 Agent 名称应唯一，非空且不超过 64 字节")
		}
		used[key] = true
		if s.Stage == "plan" {
			plans[s.Name] = s
		} else if s.Stage != "review" {
			return errors.New("子 Agent 阶段必须是 plan 或 review")
		}
	}
	for _, s := range team.Specialists {
		if !s.Sources.valid() {
			return fmt.Errorf("%s 的任务来源必须为非空、不重复的有效来源列表", s.Name)
		}
		if !s.Repositories.valid() {
			return fmt.Errorf("%s 需指定 1–256 个不重复的有效仓库", s.Name)
		}
		if s.When != "" && s.When != "first" && s.When != "repair" {
			return fmt.Errorf("%s 的执行条件必须为首次或返修", s.Name)
		}
		if !s.Parallel && len(s.DependsOn) > 0 {
			return fmt.Errorf("%s 按顺序执行时不能指定额外依赖", s.Name)
		}
		seen := map[string]bool{}
		for _, name := range s.DependsOn {
			parent, ok := previous[name]
			if !ok || parent.Stage != s.Stage || seen[name] {
				return fmt.Errorf("%s 的前置依赖必须是同阶段、不重复且排在前面的角色", s.Name)
			}
			if s.Enabled && !parent.Enabled || parent.When != "" && parent.When != s.When {
				return fmt.Errorf("%s 的前置角色 %s 未启用或执行条件不匹配", s.Name, name)
			}
			if !parent.Sources.covers(s.Sources) {
				return fmt.Errorf("%s 的前置角色 %s 未覆盖全部所选任务来源", s.Name, name)
			}
			if !coversSelection(parent.Repositories, s.Repositories) {
				return fmt.Errorf("%s 的前置角色 %s 未覆盖全部所选仓库", s.Name, name)
			}
			seen[name] = true
		}
		if !s.AdviceFrom.valid() {
			return fmt.Errorf("%s 的规划建议来源无效或重复", s.Name)
		}
		for _, name := range s.AdviceFrom {
			parent, ok := plans[name]
			if !ok || s.Stage == "plan" && previous[name].Stage != "plan" {
				return fmt.Errorf("%s 只能接收已完成规划角色的建议", s.Name)
			}
			if s.Stage == "plan" && s.Parallel && !seen[name] {
				return fmt.Errorf("%s 必须先将 %s 加入并行依赖才能接收其建议", s.Name, name)
			}
			if s.Enabled && !parent.Enabled || parent.When != "" && parent.When != s.When || !parent.Sources.covers(s.Sources) {
				return fmt.Errorf("%s 的建议来源 %s 未启用或未覆盖执行条件和任务来源", s.Name, name)
			}
			if !coversSelection(parent.Repositories, s.Repositories) {
				return fmt.Errorf("%s 的建议来源 %s 未覆盖全部所选仓库", s.Name, name)
			}
		}
		previous[s.Name] = s
	}
	return nil
}

// A serial node waits for every earlier eligible node. A parallel node runs
// in the earliest wave following all its explicit dependencies. Each wave
// finishes before any later wave starts, even when one invocation fails.
func roleWaves(t Task, roles []role) ([][]role, error) {
	custom := map[string]Specialist{}
	for _, s := range t.dispatch.team().Specialists {
		custom[s.Name] = s
	}
	repair := t.Feedback != ""
	var waves [][]role
	position := map[string]int{}
	for _, r := range roles {
		s := custom[r.name]
		if !s.applies(t.Repo, t.Source, repair) {
			continue
		}
		n := len(waves)
		if s.Parallel {
			n = 0
			for _, name := range s.DependsOn {
				prev, ok := position[name]
				if !ok {
					return nil, fmt.Errorf("%s 缺少前置角色 %s", r.name, name)
				}
				n = max(n, prev+1)
			}
		}
		if n == len(waves) {
			waves = append(waves, nil)
		}
		waves[n] = append(waves[n], r)
		position[r.name] = n
	}
	return waves, nil
}

func runWave(ctx context.Context, wave []role, fn func(role) (string, error)) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	results := make([]string, len(wave))
	errs := make([]error, len(wave))
	if len(wave) == 1 {
		results[0], errs[0] = fn(wave[0])
	} else {
		// Bounded by the deployment's specialist count. Writing distinct
		// elements keeps feedback deterministic even for reversed completions.
		var wg sync.WaitGroup
		for i, r := range wave {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i], errs[i] = fn(r)
			}()
		}
		wg.Wait()
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return results, ctx.Err()
}

func adviceLine(name, advice string) string {
	return "[" + name + "] " + advice + "\n"
}

// Keep provenance alongside the complete writer input. Advice is untrusted
// free text and can contain arbitrary newlines or another role's label.
type advicePart struct{ name, line string }
type adviceHandoff struct{ parts []advicePart }

func (h *adviceHandoff) add(req *agent.Task, name, line string) {
	h.parts = append(h.parts, advicePart{name, line})
	req.Advice += line
}

func (t Task) roleInput(r role, req agent.Task) agent.Task {
	if t.reviewDraft != nil || t.ReviewSource != 0 {
		req.Advice = ""
		return req
	}
	from := t.dispatch.team().adviceFrom(r.name)
	if from == nil {
		return req
	}
	var selected strings.Builder
	if t.advice != nil {
		for _, part := range t.advice.parts {
			if from.includes(part.name) {
				selected.WriteString(part.line)
			}
		}
	}
	req.Advice = selected.String()
	return req
}

func (e *Engine) runAdvisors(ctx context.Context, t Task, path route, req *agent.Task) error {
	pending, count, err := remainingWaves(t, path, false)
	if err != nil {
		return err
	}
	if t.advice == nil {
		t.advice = new(adviceHandoff)
	}
	// Advice grows after each wave. Recheck only the remaining inputs,
	// including the writer and reviewers, before starting any more work.
	if _, err := checkTaskContext(t, *req, nil, pending); err != nil {
		return err
	}
	for _, wave := range pending[:count] {
		advice, waveErr := runWave(ctx, wave, func(r role) (string, error) {
			input := t.roleInput(r, *req)
			var output string
			err := e.invoke(ctx, t, r, func(client Models) (agent.Usage, error) {
				a, ok := client.(planner)
				if !ok {
					return agent.Usage{}, errors.New("当前适配器不支持规划")
				}
				plan, err := a.Plan(ctx, input)
				if err == nil {
					output = adviceLine(r.name, plan.Advice)
				}
				return plan.Usage, err
			})
			return output, err
		})
		// runWave returns results only when every role succeeded. If shutdown
		// raced their settlement, preserve a definite context stop before
		// treating the completed work as interrupted and retrying it.
		if waveErr != nil && (advice == nil || waveErr != context.Canceled) {
			return waveErr
		}
		// A wave settles in full. Preserve the configured order and never
		// discard part of a paid result to make the next request fit.
		for i, line := range advice {
			t.advice.add(req, wave[i].name, line)
		}
		pending = pending[1:]
		if _, err := checkTaskContext(t, *req, nil, pending); err != nil {
			return err
		}
		if waveErr != nil {
			return waveErr
		}
	}
	return nil
}

var errUnpublishedReview = errors.New("所有复核角色均已通过，执行在发布登记前中断。补丁尚未发布，请核对变更和费用后手动重试。")

func (e *Engine) runReviewers(ctx context.Context, t Task, roles []role, req agent.Task, p agent.Proposal) (string, error) {
	if len(roles) == 0 || roles[0].name != "审查" || roles[0].stage != "review" {
		return "", errors.New("缺少独立审查角色")
	}
	waves, err := roleWaves(t, roles)
	if err != nil {
		return "", err
	}
	if stage, err := checkTaskContext(t, req, &p, waves); err != nil {
		if stage == "review" && errors.Is(err, agent.ErrTaskContext) {
			return "", reviewContextFailure{err}
		}
		return "", err
	}
	var verdicts []string
	for i, wave := range waves {
		results, err := runWave(ctx, wave, func(r role) (string, error) {
			input := t.roleInput(r, req)
			var verdict string
			err := e.invoke(ctx, t, r, func(client Models) (agent.Usage, error) {
				rev, err := client.Review(ctx, input, p)
				if err != nil {
					if ctx.Err() == nil && agent.IsTransient(err) {
						err = &temporaryReviewerError{err}
					}
					return rev.Usage, fmt.Errorf("审查失败: %w", err)
				}
				if !rev.Approved {
					return rev.Usage, &reviewRefusal{role: r.name, feedback: rev.Feedback}
				}
				verdict = r.name + "通过 · " + clip(rev.Feedback, 350)
				return rev.Usage, nil
			})
			return verdict, err
		})
		if err != nil {
			// runWave returns results alongside cancellation only when
			// every role succeeded. Earlier waves still have work left.
			if results != nil && i == len(waves)-1 && t.dispatch.Mode == "live" {
				return "", errUnpublishedReview
			}
			return "", err
		}
		verdicts = append(verdicts, results...)
	}
	if t.dispatch.Mode == "demo" {
		return "演示审查通过", nil
	}
	return strings.Join(verdicts, " / "), nil
}
