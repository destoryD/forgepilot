package pilot

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestPreviewOutline(t *testing.T) {
	e := offline(t)
	draft := OutlineRequest{Repo: "demo/checkout", Outline: "## 接口\r\n- [ ] 添加类型\n  兼容旧格式\n- [x] 已完成\n  不要导入\n2. 更新返回值\n## 已完成阶段\n* [X] 发布准备\n## 测试\n1、 添加回归\n- 更新文档"}
	tag, _ := e.Changes()
	for _, mode := range []string{"phase", "serial", "independent"} {
		draft.Order = mode
		p, err := e.PreviewOutline(draft)
		if err != nil || len(p.Steps) != 4 || p.Skipped != 2 || p.Steps[0].Description != "兼容旧格式" || p.Steps[2].Milestone != "测试" || p.Remaining != e.cfg.Daily {
			t.Fatal(p, err)
		}
		for i, step := range p.Steps {
			var want []int
			if mode == "phase" && i >= 2 {
				want = []int{1, 2}
			}
			if mode == "serial" && i > 0 {
				want = []int{i}
			}
			if !slices.Equal(step.DependsOn, want) {
				t.Fatal(mode, step)
			}
		}
	}
	if next, _ := e.Changes(); next != tag || len(e.db.Tasks) > 0 {
		t.Fatal("preview mutated state")
	}
}

func TestInvalidOutline(t *testing.T) {
	e := offline(t)
	large := ""
	for i := range 25 {
		large += fmt.Sprintf("- task %d\n", i)
	}
	for _, test := range []string{"", "## empty", "- a\n- A", "- [x] done", "- [Q] no", "- [ ]", "ignored\n- task", "- a\nmalformed", "- " + strings.Repeat("字", 141), "- a\n " + strings.Repeat("x", 701), large} {
		if _, err := e.PreviewOutline(OutlineRequest{Repo: "demo/checkout", Outline: test}); err == nil {
			t.Errorf("accepted %q", test)
		}
	}
	for _, bad := range []OutlineRequest{{Repo: "demo/checkout", Outline: "- a", Order: "custom"}, {Repo: "other/other", Outline: "- a"}} {
		if _, err := e.PreviewOutline(bad); err == nil {
			t.Fatal("unexpected scope or order")
		}
	}
}
