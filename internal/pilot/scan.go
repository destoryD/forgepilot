package pilot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

func discover(ctx context.Context, r Repo, files map[string]string, kinds []string) []candidate {
	var found []candidate
	const maxCandidates = 500
	todo, fixme, docs := slices.Contains(kinds, "todo"), slices.Contains(kinds, "fixme"), slices.Contains(kinds, "missing_doc")
	seen := map[string]bool{}
	testFiles := map[string][]string{}
	if slices.Contains(kinds, "missing_test") {
		for p, v := range files {
			if ctx.Err() != nil {
				return nil
			}
			if strings.HasSuffix(p, "_test.go") && !excluded(r, p) {
				dir := path.Dir(p)
				testFiles[dir] = append(testFiles[dir], v)
			}
		}
	}
	for _, file := range names(files) {
		if ctx.Err() != nil {
			return nil
		}
		if len(found) >= maxCandidates {
			break
		}
		if !allowed(r, file) || strings.HasSuffix(file, "_test.go") {
			continue
		}
		text := files[file]
		if strings.Contains(text, "DO NOT EDIT.") {
			continue
		}
		if !strings.HasSuffix(file, ".go") {
			if todo || fixme {
				found = append(found, taggedNotes(ctx, r, file, text, nil, nil, todo, fixme)...)
			}
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, text, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil || ast.IsGenerated(f) {
			continue
		}
		if todo || fixme {
			found = append(found, taggedNotes(ctx, r, file, text, fset, f, todo, fixme)...)
		}
		if docs {
			if entry, ok := missingGoDocs(ctx, r, file, f); ok {
				found = append(found, entry)
			}
		}
		tests := strings.TrimSuffix(file, ".go") + "_test.go"
		for _, d := range f.Decls {
			if ctx.Err() != nil {
				return nil
			}
			if len(found) >= maxCandidates {
				break
			}
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if slices.Contains(kinds, "missing_test") && fn.Name.IsExported() && allowed(r, tests) {
				_, existing := files[tests]
				covered := false
				for _, v := range testFiles[path.Dir(file)] {
					if ctx.Err() != nil {
						return nil
					}
					if strings.Contains(v, name+"(") {
						covered = true
						break
					}
				}
				if !existing && !covered && !seen[tests] {
					seen[tests] = true
					found = append(found, candidate{r.Name, "missing_test", file + "#" + name, "为 " + name + " 添加回归测试", "在 " + tests + " 中覆盖 " + name + " 的正常与边界输入，保持实现不变。", []string{file, tests}})
				}
			}
			if slices.Contains(kinds, "duplicate") {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if ctx.Err() != nil || len(found) >= maxCandidates {
						return false
					}
					stmt, ok := n.(*ast.IfStmt)
					if !ok {
						return true
					}
					other, ok := stmt.Else.(*ast.BlockStmt)
					if !ok || len(stmt.Body.List) == 0 {
						return true
					}
					txt := func(n ast.Node) string { return text[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset] }
					if txt(stmt.Body) == txt(other) {
						found = append(found, candidate{r.Name, "duplicate", fmt.Sprintf("%s#%s#%x", file, name, sha256.Sum256([]byte(txt(stmt)))), "合并 " + name + " 中重复的条件分支", "在 " + file + " 中消除重复分支，保留条件求值的副作用和返回值。", []string{file}})
					}
					return true
				})
			}
		}
	}
	return found[:min(maxCandidates, len(found))]
}
func (cfg Config) scanKinds(only, repo string) ([]string, error) {
	if repo != "" {
		if _, ok := cfg.repo(repo); !ok || slices.Contains(cfg.Disabled, repo) {
			return nil, errors.New("请选择已启用的仓库")
		}
	}
	if only == "" {
		return cfg.Scanners, nil
	}
	if !slices.Contains(cfg.Scanners, only) {
		return nil, errors.New("未启用此扫描器")
	}
	return []string{only}, nil
}

// Do not send or persist an adapter's raw error. The deadline and context
// sentinels are enough for the scheduler and webhook retry rules.
func scanReadError(err error) error {
	if err == nil {
		return nil
	}
	if until := githubRetryAt(err); !until.IsZero() {
		return &forge.RateLimitError{RetryAt: until}
	}
	for _, known := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errors.New("无法完整读取扫描来源，请检查仓库权限和网络后重试")
}

// The normal scanner can commit partial discoveries. A preview must be
// complete and stay authorized under its original configuration revision.
func (e *Engine) readScanBatch(ctx context.Context, cfg Config, r Repo, kinds []string, previewRevision string, evidence *scanEvidence) (batch []candidate, problems []error, stop bool) {
	record := func(err error) {
		if err == nil {
			return
		}
		if previewRevision != "" || errors.Is(err, forge.ErrRateLimited) {
			stop = true
		}
		problems = append(problems, err)
	}
	ready := func() bool {
		if !stop && previewRevision != "" {
			e.mu.Lock()
			record(e.checkPreviewLocked(ctx, previewRevision))
			e.mu.Unlock()
		}
		return !stop
	}
	if cfg.Mode == "live" {
		if err := e.githubLimit(); err != nil {
			record(scanReadError(err))
			return batch, problems, true
		}
	}
	if cfg.Mode == "live" && slices.Contains(kinds, "issue") && ready() {
		issues, err := e.forge.Issues(ctx, r.Name, cfg.Label)
		record(scanReadError(err))
		for _, i := range issues {
			if i.Number <= 0 || strings.TrimSpace(i.Title) == "" {
				record(errors.New("GitHub Issue 缺少有效编号或标题，已跳过"))
				continue
			}
			x := issueCandidate(r.Name, i)
			if previewRevision != "" {
				// Inspect the complete title before the persisted title's byte cap.
				x.title = fmt.Sprintf("#%d %s", i.Number, i.Title)
			}
			batch = append(batch, x)
		}
	}
	if cfg.Mode == "live" && slices.Contains(kinds, "ci") && ready() {
		sha, info, err := e.forge.BaseFailure(ctx, r.Name, r.Base)
		if evidence != nil {
			evidence.CIBase = sha
		}
		if err != nil {
			record(scanReadError(err))
		} else if info != "" {
			batch = append(batch, candidate{r.Name, "ci", sha, fmt.Sprintf("修复 %s 上的失败检查 · %.10s", r.Base, sha), "检查基准分支失败的原因。若问题已经修复或只与外部环境有关，不要修改代码。保持测试严格度。\n" + info, nil})
		}
	}
	if ctx.Err() == nil && slices.ContainsFunc(kinds, fileScanner) && ready() {
		files := samples()
		if cfg.Mode == "live" {
			s, err := e.repositorySnapshot(ctx, r)
			files = s.Files
			if evidence != nil {
				evidence.Head = s.SHA
			}
			if err != nil {
				record(scanReadError(err))
				files = nil
			}
		}
		found := discover(ctx, r, files, kinds)
		if evidence != nil {
			evidence.capture(files, found)
		}
		batch = append(batch, found...)
	}
	return batch, problems, stop
}

var ErrScanBusy = errors.New("扫描正在进行")

func (e *Engine) Scan(ctx context.Context, only string) (int, error) {
	return e.ScanRepository(ctx, only, "")
}
func (e *Engine) ScanRepository(ctx context.Context, only, repo string) (int, error) {
	return e.manualScan(ctx, only, repo, nil)
}

func (e *Engine) manualScan(ctx context.Context, only, repo string, guard *scanGuard) (int, error) {
	if !e.scanning.TryLock() {
		return 0, ErrScanBusy
	}
	defer e.scanning.Unlock()
	return e.scanRepository(ctx, only, repo, nil, guard)
}

func (e *Engine) automaticScan(ctx context.Context, only, repo string, plan *Schedule) (int, error) {
	if err := e.acquireAutomaticScan(ctx, plan != nil); err != nil {
		if err == quota {
			return 0, nil
		}
		return 0, err
	}
	defer e.scanning.Unlock()
	return e.scanRepository(ctx, only, repo, plan, nil)
}

// Both callers hold the scan mutex through the final state write.
func (e *Engine) scanRepository(ctx context.Context, only, repo string, plan *Schedule, guard *scanGuard) (int, error) {
	cfg, kinds, err := e.scanSettings(only, repo, guard)
	if err != nil {
		return 0, err
	}
	limits := cfg.Workflow.effective()
	limit := int(limits.ScanLimit)
	if plan != nil {
		// A preview handoff can take time. Check again before repository I/O.
		// Zero daily seats means stop, unlike a zero per-scan cap.
		e.mu.Lock()
		remaining, err := e.scheduleSlotsLocked()
		e.mu.Unlock()
		if err == quota {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		limit = stricterScanLimit(stricterScanLimit(limit, plan.runLimit), remaining)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(limits.ScanTimeout)*time.Second)
	defer cancel()
	n := 0
	var problems []error
scan:
	for _, r := range cfg.Repos {
		if ctx.Err() != nil {
			problems = append(problems, ctx.Err())
			break
		}
		batch, failed, stop := e.readScanBatch(ctx, cfg, r, kinds, "", nil)
		problems = append(problems, failed...)
		if ctx.Err() != nil {
			problems = append(problems, ctx.Err())
			break
		}
		for _, x := range batch {
			if ctx.Err() != nil {
				problems = append(problems, ctx.Err())
				break scan
			}
			err := e.enqueueContext(ctx, x, plan)
			if plan != nil && err == quota {
				// A concurrent writer took the last seat. Keep any independent
				// read errors and all successfully admitted tasks.
				break scan
			}
			switch err {
			case nil:
				n++
				if limit > 0 && n >= limit {
					break scan
				}
			case duplicate:
				continue
			default:
				problems = append(problems, err)
			}
			if err != nil {
				break
			}
		}
		if stop {
			break
		}
	}
	err = errors.Join(problems...)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.db.Scan = fmt.Sprintf("%s · 新增 %d 项", now().Format("15:04 UTC"), n)
	if err != nil {
		e.db.Scan += " · " + clip(err.Error(), 350)
	}
	return n, errors.Join(err, e.save())
}
