package pilot

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// Documentation jobs get a stricter policy than ordinary code jobs. Compare
// original lines byte for byte and allow only new documentation comment lines
// recognized by the parser. A comment-looking line inside a literal is code.
func checkDiscoveryPatch(t Task, base, changes map[string]string) error {
	if t.Source != "missing_doc" {
		return nil
	}
	if len(t.Files) != 1 || len(changes) != 1 {
		return errors.New("文档任务只能修改原始目标文件")
	}
	name := t.Files[0]
	old, exists := base[name]
	updated, changed := changes[name]
	if !exists || !changed || !safeName(name) || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || len(updated) > 1<<20 {
		return errors.New("文档任务的目标文件无效")
	}
	parse := func(fset *token.FileSet, body string) (*ast.File, error) {
		f, err := parser.ParseFile(fset, name, body, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil || ast.IsGenerated(f) {
			return nil, errors.New("文档任务仅支持可解析的非生成 Go 源文件")
		}
		return f, nil
	}
	before, err := parse(token.NewFileSet(), old)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	after, err := parse(fset, updated)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if len(undocumented(ctx, after)) >= len(undocumented(ctx, before)) {
		return errors.New("文档任务未减少缺少注释的导出声明")
	}
	allowedLines := map[int]bool{}
	add := func(group *ast.CommentGroup) {
		if group == nil {
			return
		}
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "// ") && !strings.HasPrefix(c.Text, "// +build") {
				allowedLines[fset.PositionFor(c.Pos(), false).Line] = true
			}
		}
	}
	for _, decl := range after.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() {
				add(d.Doc)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name.IsExported() {
						add(s.Doc)
						add(d.Doc)
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							add(s.Doc)
							add(d.Doc)
							break
						}
					}
				}
			}
		}
	}
	original := strings.SplitAfter(old, "\n")
	for i, line := range strings.SplitAfter(updated, "\n") {
		if len(original) > 0 && line == original[0] {
			original = original[1:]
			continue
		}
		if !allowedLines[i+1] || !strings.HasPrefix(strings.TrimLeft(line, " \t"), "// ") {
			return errors.New("文档任务只允许在导出声明前新增以 // 和空格开头的注释行")
		}
	}
	if len(original) != 0 {
		return errors.New("文档任务不能删除原有内容")
	}
	return nil
}
