package pilot

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

func fileScanner(kind string) bool {
	switch kind {
	case "todo", "fixme", "missing_doc", "missing_test", "duplicate":
		return true
	}
	return false
}

// Only explicit, single-line opt-in markers are actionable. For Go files,
// consult the AST so apparent comments in raw string literals are ignored.
func taggedNotes(ctx context.Context, r Repo, file, text string, fset *token.FileSet, f *ast.File, todo, fixme bool) []candidate {
	if !(todo && strings.Contains(text, "TODO(forgepilot):") || fixme && strings.Contains(text, "FIXME(forgepilot):")) {
		return nil
	}
	var found []candidate
	seen := map[string]bool{}
	count := map[string]int{}
	add := func(line string) {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "//") {
			trimmed = trimmed[2:]
		} else if strings.HasPrefix(trimmed, "#") {
			trimmed = trimmed[1:]
		} else {
			return
		}
		tag, title, ok := strings.Cut(strings.TrimLeft(trimmed, " \t"), ":")
		title = strings.TrimSpace(title)
		if !ok || title == "" {
			return
		}
		var source string
		switch {
		case todo && tag == "TODO(forgepilot)":
			source = "todo"
		case fixme && tag == "FIXME(forgepilot)":
			source = "fixme"
		default:
			return
		}
		if count[source] >= 4 || seen[tag+title] {
			return
		}
		seen[tag+title] = true
		count[source]++
		found = append(found, candidate{r.Name, source, file + "#" + title, clip(title, 220), "处理 " + file + " 中这条 " + tag + "，验证结果后只移除该标记。", []string{file}})
	}
	full := func() bool { return (!todo || count["todo"] == 4) && (!fixme || count["fixme"] == 4) }
	if f == nil {
		for line := range strings.SplitSeq(text, "\n") {
			if ctx.Err() != nil || full() {
				break
			}
			add(line)
		}
		return found
	}
	for _, group := range f.Comments {
		for _, comment := range group.List {
			if ctx.Err() != nil || full() {
				return found
			}
			if !strings.HasPrefix(comment.Text, "//") {
				continue
			}
			pos := fset.PositionFor(comment.Pos(), false)
			if strings.TrimSpace(text[pos.Offset-pos.Column+1:pos.Offset]) == "" {
				add(comment.Text)
			}
		}
	}
	return found
}

func receiverName(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.StarExpr:
		return receiverName(v.X)
	case *ast.ParenExpr:
		return receiverName(v.X)
	case *ast.IndexExpr:
		return receiverName(v.X)
	case *ast.IndexListExpr:
		return receiverName(v.X)
	}
	return ""
}

// A group-level comment documents all its specs. Inline trailing comments
// are not Go doc comments. Include exported methods with their receiver name.
func undocumented(ctx context.Context, f *ast.File) []string {
	var names []string
	documented := func(group *ast.CommentGroup) bool { return group != nil && strings.TrimSpace(group.Text()) != "" }
	for _, decl := range f.Decls {
		if ctx.Err() != nil {
			return nil
		}
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() && !documented(d.Doc) {
				name := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) > 0 {
					if recv := receiverName(d.Recv.List[0].Type); recv != "" {
						name = recv + "." + name
					}
				}
				names = append(names, name)
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT || documented(d.Doc) {
				continue
			}
			for _, spec := range d.Specs {
				if ctx.Err() != nil {
					return nil
				}
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name.IsExported() && !documented(s.Doc) {
						names = append(names, s.Name.Name)
					}
				case *ast.ValueSpec:
					if documented(s.Doc) {
						continue
					}
					for _, name := range s.Names {
						if name.IsExported() {
							names = append(names, name.Name)
						}
					}
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func missingGoDocs(ctx context.Context, r Repo, file string, f *ast.File) (candidate, bool) {
	names := undocumented(ctx, f)
	if len(names) == 0 {
		return candidate{}, false
	}
	title := "为 " + clip(file, 150) + " 补充 Go 文档注释"
	desc := fmt.Sprintf("只在 %s 中为缺少文档的导出声明添加以名称开头的 // 注释。共 %d 项，包括 %s。保持原有代码、空行、注释和指令不变，不创建新文件。", file, len(names), clip(strings.Join(names, "、"), 1600))
	return candidate{r.Name, "missing_doc", file + "#" + digest(names), title, desc, []string{file}}, true
}
