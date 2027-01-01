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

type KnowledgeHistory struct {
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Status   string           `json:"status"`
	Updated  time.Time        `json:"updated_at"`
	Archived bool             `json:"archived"`
	Files    []string         `json:"files,omitempty"`
	PR       int              `json:"pr_number,omitempty"`
	URL      string           `json:"pr_url,omitempty"`
	Failure  string           `json:"failure,omitempty"`
	Lesson   *KnowledgeLesson `json:"lesson,omitempty"`
}

type KnowledgePage struct {
	Repo           string             `json:"repo"`
	Base           string             `json:"base"`
	Indexed        bool               `json:"indexed"`
	SHA            string             `json:"sha,omitempty"`
	IndexedAt      *time.Time         `json:"indexed_at,omitempty"`
	Languages      map[string]int     `json:"languages"`
	FileCount      int                `json:"file_count"`
	SymbolCount    int                `json:"symbol_count"`
	Truncated      bool               `json:"truncated"`
	Files          []IndexFile        `json:"files"`
	History        []KnowledgeHistory `json:"history"`
	FileMatches    int                `json:"file_matches"`
	HistoryMatches int                `json:"history_matches"`
	Page           int                `json:"page"`
	Pages          int                `json:"pages"`
}

const snapshotFailurePrefix = "获取仓库失败: "

func failureGroup(t *Task) string {
	if t.Status != "failed" {
		return ""
	}
	// A snapshot outage preserves the original phase like a model outage.
	// Classify it by the engine's prefix before inspecting remote text.
	if strings.HasPrefix(t.Error, snapshotFailurePrefix) {
		return "仓库与发布"
	}
	// A retained patch passed its tests. The operator guidance mentions
	// both tests and review, but neither supplied a negative verdict.
	switch t.ReviewStop {
	case reviewService:
		return "模型调用"
	case reviewCapacity:
		return "模型名额等待超时"
	}
	// Do not expose raw exception messages or remote service responses.
	msg := strings.ToLower(t.Error)
	for _, rule := range []struct {
		label string
		words []string
	}{
		{"执行超时", []string{"超时", "deadline", "timeout"}},
		{"测试失败", []string{"测试", "test", "docker"}},
		{"审查未通过", []string{"审查", "review"}},
		{"模型调用", []string{"模型", "model", "agent"}},
		{"仓库与发布", []string{"仓库", "分支", "github", "发布"}},
		{"任务中断", []string{"中断", "取消", "cancel"}},
	} {
		for _, word := range rule.words {
			if strings.Contains(msg, word) {
				return rule.label
			}
		}
	}
	return "执行失败"
}

func searchMatch(words []string, text string) bool {
	if len(words) == 0 {
		return true
	}
	text = strings.ToLower(text)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// Short numeric keywords should match a title or path, not random fragments
// of an opaque task ID. A hash-prefixed PR number selects that exact PR.
func historyMatch(words []string, item KnowledgeHistory) bool {
	category := item.Failure
	if item.Lesson != nil {
		category = item.Lesson.Category
	}
	text := strings.ToLower(strings.Join([]string{item.Title, item.Status, category, strings.Join(item.Files, " ")}, " "))
	number := ""
	if item.PR > 0 {
		number = fmt.Sprintf("#%d", item.PR)
		text += " pr " + number
	}
	for _, word := range words {
		if len(word) > 1 && word[0] == '#' && strings.Trim(word[1:], "0123456789") == "" {
			if word != number {
				return false
			}
			continue
		}
		if !strings.Contains(text, word) && !(len(word) >= 6 && strings.HasPrefix(item.ID, word)) {
			return false
		}
	}
	return true
}

func knowledgeRow(t *Task, r Repo, live bool) KnowledgeHistory {
	titleBytes := 480
	if t.Source == "manual" {
		titleBytes = 160 * utf8.UTFMax // retain all valid manual titles, including four-byte code points
	}
	item := KnowledgeHistory{ID: t.ID, Title: clip(publicText(t.Title), titleBytes), Status: t.Status, Updated: t.Updated, Archived: t.Archived, Failure: failureGroup(t)}
	if live && t.Number > 0 {
		item.PR = t.Number
		// Never trust URLs returned by external services or old state.
		item.URL = fmt.Sprintf("https://github.com/%s/pull/%d", r.Name, t.Number)
	}
	for _, p := range t.Files {
		if indexPath(p) && allowed(r, p) {
			item.Files = append(item.Files, p)
		}
		if len(item.Files) == 50 {
			break
		}
	}
	return item
}

func (k *KnowledgePage) matchHistory(item KnowledgeHistory, words []string, offset, limit int) {
	if len(words) > 0 && !historyMatch(words, item) {
		return
	}
	if k.HistoryMatches >= offset && len(k.History) < limit {
		k.History = append(k.History, item)
	}
	k.HistoryMatches++
}

func matchingFiles(k *KnowledgePage, repo Repo, idx RepoIndex, words []string, offset, limit int, show bool) {
	var exact, other []IndexFile
	for _, f := range idx.Files {
		// Recheck restored records against the current deployment allowlist.
		if !allowed(repo, f.Path) {
			continue
		}
		k.FileCount++
		k.Languages[f.Language]++
		k.SymbolCount += len(f.Symbols)
		if !show {
			continue
		}
		hit := false
		if len(words) > 0 {
			var text strings.Builder
			text.WriteString(f.Path + " " + f.Language)
			for _, s := range f.Symbols {
				text.WriteByte(' ')
				text.WriteString(s.Name)
				hit = hit || slices.Contains(words, strings.ToLower(s.Name))
			}
			if !searchMatch(words, text.String()) {
				continue
			}
		}
		if hit {
			exact = append(exact, f)
		} else {
			other = append(other, f)
		}
	}
	results := append(exact, other...)
	k.FileMatches = len(results)
	for _, file := range results[min(offset, len(results)):min(offset+limit, len(results))] {
		file.Symbols = slices.Clone(file.Symbols)
		k.Files = append(k.Files, file)
	}
}

// SearchKnowledge only reads the local cache and bounded public task fields.
// The live repository is contacted exclusively by an explicit Reindex.
func (e *Engine) SearchKnowledge(name, query, kind string, page int) (KnowledgePage, error) {
	var out KnowledgePage
	words := strings.Fields(strings.ToLower(query))
	if len(words) > 8 || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 120 || strings.IndexFunc(query, unicode.IsControl) >= 0 {
		return out, errors.New("搜索最多 120 个字符、8 个关键词")
	}
	if !slices.Contains([]string{"", "all", "files", "tasks", "prs", "failures", "lessons"}, kind) || page < 1 || page > 100000 {
		return out, errors.New("无效的筛选类型或页码")
	}
	const limit = 12
	offset := (page - 1) * limit
	e.mu.Lock()
	r, ok := e.cfg.repo(name)
	if !ok || e.disabled(name) {
		e.mu.Unlock()
		return out, errIndexRepo
	}
	out = KnowledgePage{Repo: name, Base: r.Base, Page: page, Languages: map[string]int{}, Files: []IndexFile{}, History: []KnowledgeHistory{}}
	idx, indexed := e.db.Knowledge[name]
	var lessons []lessonSnapshot
	if kind != "files" {
		checked := goalVisibility{}
		for _, t := range e.db.Tasks {
			if t.Repo != name || kind == "prs" && (e.cfg.Mode != "live" || t.Number <= 0) || kind == "failures" && t.Status != "failed" {
				continue
			}
			// Exclude private rows before the fast path counts unrendered pages.
			if e.hideTaskContent(t, checked) || e.containsModelCredential(t.Title) || slices.ContainsFunc(t.Files, e.privateKnowledge) {
				continue
			}
			if kind == "lessons" {
				if lesson, ok := e.captureLesson(r, t); ok {
					lessons = append(lessons, lesson)
				}
				continue
			}
			if len(words) == 0 && (out.HistoryMatches < offset || len(out.History) >= limit) {
				out.HistoryMatches++
				continue
			}
			out.matchHistory(knowledgeRow(t, r, e.cfg.Mode == "live"), words, offset, limit)
		}
	}
	if len(lessons) > 0 {
		r.ExcludePaths = slices.Clone(r.ExcludePaths)
	}
	e.mu.Unlock()
	for _, lesson := range lessons {
		if lesson.visible(r) {
			out.matchHistory(lesson.row, words, offset, limit)
		}
	}
	if indexed && idx.Scope == indexScope(r) {
		idx = e.filteredKnowledge(idx)
		out.Indexed = true
		out.SHA = idx.SHA
		out.IndexedAt = &idx.IndexedAt
		out.Truncated = idx.Truncated
		matchingFiles(&out, r, idx, words, offset, limit, kind == "" || kind == "all" || kind == "files")
	}
	out.Pages = max(1, (max(out.FileMatches, out.HistoryMatches)+limit-1)/limit)
	if page > out.Pages {
		return KnowledgePage{}, errors.New("页码超出结果范围，请返回首页")
	}
	return out, nil
}
