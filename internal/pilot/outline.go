package pilot

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// The outline parser is intentionally deterministic. It previews a proposed
// plan only. CreateGoal revalidates the edited result and the admission quota.
type OutlineRequest struct {
	Repo    string `json:"repo"`
	Outline string `json:"outline"`
	Order   string `json:"order"`
}
type OutlinePreview struct {
	Steps     []GoalStep `json:"steps"`
	Skipped   int        `json:"skipped"`
	Remaining int        `json:"remaining"`
}

var (
	outlineHeading = regexp.MustCompile(`^#{1,6}[ \t]+(.+)$`)
	outlineItem    = regexp.MustCompile(`^(?:[-+*]|[0-9]{1,3}[.)、])[ \t]+(.+)$`)
	outlineBox     = regexp.MustCompile(`^\[([xX ])\](?:[ \t]+(.*))?$`)
)

func (e *Engine) PreviewOutline(input OutlineRequest) (OutlinePreview, error) {
	var result OutlinePreview
	if input.Order == "" {
		input.Order = "phase"
	}
	if input.Order != "phase" && input.Order != "serial" && input.Order != "independent" {
		return result, errors.New("请选择阶段顺序、逐项执行或独立执行")
	}
	if !goalField(input.Outline, 22000, true) {
		return result, errors.New("任务清单最多 22000 个字符，请移除控制字符")
	}
	var milestone string
	var previous, current []int
	var inItem, skip bool
	for i, raw := range strings.Split(strings.ReplaceAll(input.Outline, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if heading := outlineHeading.FindStringSubmatch(line); heading != nil {
			if len(current) > 0 {
				previous = current
				current = nil
			}
			milestone = strings.TrimSpace(heading[1])
			if !goalField(milestone, 40, false) {
				return result, fmt.Errorf("第 %d 行里程碑超过 40 个字符或包含控制字符", i+1)
			}
			inItem, skip = false, false
			continue
		}
		match := outlineItem.FindStringSubmatch(line)
		if match == nil {
			if !inItem || raw[0] != ' ' && raw[0] != '\t' {
				return result, fmt.Errorf("第 %d 行无法识别，请使用列表项、标题或缩进的任务说明", i+1)
			}
			if !skip {
				last := &result.Steps[len(result.Steps)-1]
				last.Description = strings.TrimSpace(last.Description + "\n" + line)
				if !goalField(last.Description, 700, true) {
					return result, fmt.Errorf("第 %d 行任务说明超过 700 个字符", i+1)
				}
			}
			continue
		}
		title := strings.TrimSpace(match[1])
		inItem, skip = true, false
		if box := outlineBox.FindStringSubmatch(title); box != nil {
			title = strings.TrimSpace(box[2])
			skip = box[1] != " "
		} else if strings.HasPrefix(title, "[") {
			return result, fmt.Errorf("第 %d 行复选框格式不正确", i+1)
		}
		if title == "" {
			return result, fmt.Errorf("第 %d 行缺少任务名", i+1)
		}
		if skip {
			result.Skipped++
			continue
		}
		if len(result.Steps) >= maxGoalSteps {
			return result, fmt.Errorf("待执行事项超过 %d 项，请拆成多个目标", maxGoalSteps)
		}
		step := GoalStep{Title: title, Milestone: milestone}
		switch input.Order {
		case "phase":
			step.DependsOn = append([]int(nil), previous...)
		case "serial":
			if n := len(result.Steps); n > 0 {
				step.DependsOn = []int{n}
			}
		}
		result.Steps = append(result.Steps, step)
		current = append(current, len(result.Steps))
	}
	if len(result.Steps) == 0 {
		return result, errors.New("清单没有未完成的任务")
	}
	p, err := normalizePlan(GoalRequest{Repo: input.Repo, Title: "清单预览", Steps: result.Steps})
	if err != nil {
		return result, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.cfg.repo(p.Repo); !ok || e.disabled(p.Repo) {
		return result, errors.New("请选择启用的仓库")
	}
	e.day()
	result.Steps = p.Steps
	result.Remaining = max(0, e.cfg.Daily-e.db.Today)
	return result, nil
}
