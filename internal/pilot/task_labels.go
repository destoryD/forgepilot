package pilot

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxTaskLabels     = 12
	maxTaskLabelRunes = 24
)

func normalizeTaskLabels(labels []string) ([]string, error) {
	if len(labels) > maxTaskLabels {
		return nil, errors.New("每个任务最多设置 12 个标签")
	}
	var out []string
	for _, raw := range labels {
		name := strings.Trim(raw, " ")
		if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxTaskLabelRunes {
			return nil, errors.New("每个标签须为 1–24 个字符")
		}
		for _, r := range name {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune(" -_.+/:", r) {
				return nil, errors.New("标签仅支持文字、数字、组合标记、普通空格及 -_.+/:")
			}
		}
		if slices.ContainsFunc(out, func(old string) bool { return strings.EqualFold(old, name) }) {
			return nil, errors.New("任务标签不能重复，比较时忽略大小写")
		}
		out = append(out, name)
	}
	return out, nil
}

// SetTaskLabels replaces local metadata. A missing list is different from an
// intentional empty array. Keep lifecycle times, approval IDs, dispatch data
// and inbox identities unchanged, even when a worker or reviewer is active.
func (e *Engine) SetTaskLabels(id string, labels []string) error {
	if labels == nil {
		return errors.New("请提供标签数组，清空请传空数组")
	}
	next, err := normalizeTaskLabels(labels)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return errors.New("请先修复数据存储")
	}
	t := e.find(id)
	if t == nil {
		return errors.New("找不到任务")
	}
	if t.Archived {
		return errors.New("请先恢复已归档任务")
	}
	if slices.Equal(t.Labels, next) {
		return nil
	}
	previous := t.Labels
	t.Labels = next
	if e.save() != nil {
		t.Labels = previous
		return errors.New("任务标签写入失败，调度已暂停")
	}
	return nil
}
