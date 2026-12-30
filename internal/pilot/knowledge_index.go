package pilot

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"forgepilot/internal/forge"
)

const (
	knowledgeLimit = 64
	indexByteLimit = 128 << 10
	indexFileLimit = 1200
	symbolLimit    = 24
)

type Symbol struct {
	Name string `json:"name"`
	Line int    `json:"line"`
}

type IndexFile struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Symbols  []Symbol `json:"symbols,omitempty"`
}

type RepoIndex struct {
	Scope     string      `json:"scope"`
	SHA       string      `json:"sha"`
	IndexedAt time.Time   `json:"indexed_at"`
	Files     []IndexFile `json:"files"`
	Truncated bool        `json:"truncated"`
}

var indexLanguages = map[string]string{
	".go": "Go", ".js": "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript",
	".jsx": "JavaScript", ".ts": "TypeScript", ".tsx": "TypeScript", ".py": "Python",
	".rs": "Rust", ".java": "Java", ".kt": "Kotlin", ".rb": "Ruby", ".php": "PHP",
	".css": "CSS", ".html": "HTML", ".vue": "Vue", ".md": "Markdown", ".sh": "Shell",
	".c": "C", ".cpp": "C++", ".h": "Header", ".cs": "C#", ".swift": "Swift",
	".sql": "SQL", ".json": "JSON", ".yaml": "YAML", ".yml": "YAML",
}

func indexLanguage(name string) string {
	if lang := indexLanguages[strings.ToLower(path.Ext(name))]; lang != "" {
		return lang
	}
	return "Other"
}

var (
	knowledgeSHA      = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
	indexID           = regexp.MustCompile(`^[\pL_$][\pL\pN_$]*$`)
	jsDeclaration     = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:async\s+)?(?:function\s*\*?\s+|(?:class|const|let|var|interface|type|enum)\s+)([$\w]+)`)
	indexDeclarations = map[string]*regexp.Regexp{
		"JavaScript": jsDeclaration, "TypeScript": jsDeclaration,
		"Python": regexp.MustCompile(`^\s*(?:async\s+)?(?:def|class)\s+(\w+)`),
		"Rust":   regexp.MustCompile(`^\s*(?:pub\s+)?(?:async\s+)?(?:fn|struct|enum|trait|type)\s+(\w+)`),
	}
)

func indexPath(name string) bool {
	return safeName(name) && !strings.Contains(name, "fp1_") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validSymbol(name string) bool {
	return len(name) <= 96 && name != "_" && !strings.HasPrefix(name, "fp1_") && indexID.MatchString(name)
}

func (e *Engine) extractSymbols(file, language, text string) ([]Symbol, bool) {
	if language != "Go" && indexDeclarations[language] == nil {
		return nil, false
	}
	if len(text) > 256<<10 {
		return nil, true
	}
	var symbols []Symbol
	skipped := false
	add := func(name string, line int) {
		if !validSymbol(name) || e.privateKnowledge(name) {
			return
		}
		if len(symbols) >= symbolLimit {
			skipped = true
			return
		}
		// Submatches can otherwise keep an entire source file alive.
		symbols = append(symbols, Symbol{strings.Clone(name), line})
	}
	if language == "Go" {
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, file, text, parser.SkipObjectResolution)
		if err != nil {
			return nil, true
		}
		ident := func(id *ast.Ident) { add(id.Name, set.PositionFor(id.Pos(), false).Line) }
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				ident(d.Name)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						ident(s.Name)
					case *ast.ValueSpec:
						for _, id := range s.Names {
							ident(id)
						}
					}
				}
			}
			if skipped {
				break
			}
		}
	} else {
		matcher := indexDeclarations[language]
		line := 0
		for row := range strings.Lines(text) {
			line++
			if match := matcher.FindStringSubmatch(row); match != nil {
				add(match[1], line)
				if skipped {
					break
				}
			}
		}
	}
	return symbols, skipped
}

// Keep the prior hash for deployments that have no exclusion rules.
func indexScope(repo Repo) string {
	scope := []any{repo.Name, repo.Base, repo.Paths}
	if len(repo.ExcludePaths) > 0 {
		scope = append(scope, repo.ExcludePaths)
	}
	raw, _ := json.Marshal(scope)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (e *Engine) buildIndex(ctx context.Context, repo Repo, snapshot forge.Snapshot) (RepoIndex, error) {
	if !knowledgeSHA.MatchString(snapshot.SHA) {
		return RepoIndex{}, errors.New("仓库快照版本无效")
	}
	index := RepoIndex{Scope: indexScope(repo), SHA: snapshot.SHA, IndexedAt: now()}
	remaining := indexByteLimit - 512 // fixed-size metadata, commas counted below
	for _, name := range names(snapshot.Files) {
		if err := ctx.Err(); err != nil {
			return RepoIndex{}, err
		}
		if !indexPath(name) || !allowed(repo, name) || e.privateKnowledge(name) {
			continue
		}
		if len(index.Files) == indexFileLimit {
			index.Truncated = true
			break
		}
		item := IndexFile{Path: name, Language: indexLanguage(name)}
		var skipped bool
		item.Symbols, skipped = e.extractSymbols(name, item.Language, snapshot.Files[name])
		index.Truncated = index.Truncated || skipped
		raw, err := json.Marshal(item)
		if err != nil {
			return RepoIndex{}, err
		}
		remaining -= len(raw) + 1
		if remaining < 0 {
			index.Truncated = true
			break
		}
		index.Files = append(index.Files, item)
	}
	return index, nil
}

func validateKnowledge(indices map[string]RepoIndex) error {
	if len(indices) > knowledgeLimit {
		return errors.New("too many repository indices")
	}
	for name, index := range indices {
		if len(name) > 512 || name == "" || index.IndexedAt.IsZero() || len(index.Files) > indexFileLimit ||
			!knowledgeSHA.MatchString(index.SHA) || len(index.Scope) != 64 || !knowledgeSHA.MatchString(index.Scope) {
			return errors.New("invalid repository index")
		}
		previous := ""
		for _, f := range index.Files {
			if !indexPath(f.Path) || f.Path <= previous || f.Language != indexLanguage(f.Path) || len(f.Symbols) > symbolLimit {
				return errors.New("invalid repository index file")
			}
			previous = f.Path
			for _, s := range f.Symbols {
				if !validSymbol(s.Name) || s.Line < 1 || s.Line > 1<<20 {
					return errors.New("invalid symbol in index")
				}
			}
		}
		if b, err := json.Marshal(index); err != nil || len(b) > indexByteLimit {
			return errors.New("repository index too large")
		}
	}
	return nil
}

var errIndexRepo = errors.New("请选择已启用的仓库")

// Reindex shares the snapshot concurrency gate with repository scans. It never
// invokes a model, reads a checkout from the host, or writes to a repository.
func (e *Engine) Reindex(ctx context.Context, name string) error {
	if !e.scanning.TryLock() {
		return errors.New("已有扫描或索引任务正在执行，请稍后再试")
	}
	defer e.scanning.Unlock()
	cfg := e.configuration()
	repo, ok := cfg.repo(name)
	if !ok || slices.Contains(cfg.Disabled, name) {
		return errIndexRepo
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(120, cfg.Workflow.effective().ScanTimeout))*time.Second)
	defer cancel()
	var snap forge.Snapshot
	if cfg.Mode == "demo" {
		snap.Files = samples()
		b, _ := json.Marshal(snap.Files)
		snap.SHA = fmt.Sprintf("%x", sha256.Sum256(b))
	} else {
		var err error
		snap, err = e.repositorySnapshot(ctx, repo)
		if err != nil {
			return errors.New("无法读取仓库快照，请检查权限、基准分支和网络")
		}
	}
	index, err := e.buildIndex(ctx, repo, snap)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	current, ok := e.cfg.repo(name)
	if !ok || e.disabled(name) || indexScope(current) != index.Scope {
		return errIndexRepo
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	old := e.db.Knowledge
	next := maps.Clone(old)
	if next == nil {
		next = map[string]RepoIndex{}
	}
	if _, exists := next[name]; !exists && len(next) >= knowledgeLimit {
		var oldest string
		for k, v := range next {
			if oldest == "" || v.IndexedAt.Before(next[oldest].IndexedAt) || v.IndexedAt.Equal(next[oldest].IndexedAt) && k < oldest {
				oldest = k
			}
		}
		delete(next, oldest)
	}
	next[name] = index
	e.db.Knowledge = next
	if err := e.save(); err != nil {
		e.db.Knowledge = old
		return errors.New("索引保存失败，请检查数据卷")
	}
	return nil
}
