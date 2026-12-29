package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type knowledgeSource struct {
	Forge
	snap    forge.Snapshot
	err     error
	calls   int
	started chan struct{}
	release chan struct{}
}

func (s *knowledgeSource) Snapshot(ctx context.Context, repo, branch string) (forge.Snapshot, error) {
	s.calls++
	if repo != "org/project" || branch != "main" {
		return forge.Snapshot{}, errors.New("unexpected target")
	}
	if s.started != nil {
		close(s.started)
		select {
		case <-s.release:
		case <-ctx.Done():
			return forge.Snapshot{}, ctx.Err()
		}
	}
	return s.snap, s.err
}

func knowledgeEngine(t *testing.T) (*Engine, *knowledgeSource) {
	t.Helper()
	c := Defaults()
	c.Mode, c.Data = "live", t.TempDir()
	c.Endpoint, c.Model, c.InputPrice, c.OutputPrice = "https://model.invalid/v1", "sample", 1, 2
	c.Repos = []Repo{{Name: "org/project", Base: "main", Paths: []string{"src/"}, Image: "alpine:3.22", Command: []string{"sh", "test.sh"}}}
	source := &knowledgeSource{snap: forge.Snapshot{SHA: strings.Repeat("a", 40), Files: map[string]string{
		"src/store.go":  "package store\n//line bad:500\ntype Store struct{}\nfunc (Store) Checkout() string { return \"private-body\" }\n",
		"src/app.ts":    "export interface Cart {}\nexport async function submitCart() {}\n",
		"src/router.js": "export const Router = () => 'private-body'\n",
		"src/py.py":     "class Price:\n    def compute(self): pass\n",
		"src/index.rs":  "pub fn map_code() {}\n",
		"src/secret.go": "package src",
		"src/.env":      "private-body", "src/../outside.go": "package x",
		"tests/no.go": "package tests", "src/file.md": "private-body",
	}}}
	e, err := Open(c, source, &agent.Client{}, agent.Test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, source
}

func TestKnowledgeIndexPersistenceScopeAndPrivacy(t *testing.T) {
	e, source := knowledgeEngine(t)
	const repo = "org/project"
	k, err := e.SearchKnowledge(repo, "", "", 1)
	if err != nil || k.Indexed || source.calls != 0 {
		t.Fatal(k, err)
	}
	if err := e.Reindex(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"Store Checkout", "cart SUBMITCART", "Router", "price compute", "map_code"} {
		result, err := e.SearchKnowledge(repo, term, "all", 1)
		if err != nil || !result.Indexed || result.FileCount != 6 || result.SymbolCount != 8 || result.FileMatches != 1 || result.Languages["Go"] != 1 || result.SHA != source.snap.SHA {
			t.Fatal(term, result, err)
		}
		if term == "Store Checkout" && result.Files[0].Symbols[1].Line != 4 {
			t.Fatal("line directive redirected symbol")
		}
	}
	view, _ := e.View()
	if strings.Contains(string(view), "knowledge") || strings.Contains(string(view), "Checkout") {
		t.Fatal("index leaked into public state")
	}
	raw, err := os.ReadFile(filepath.Join(e.cfg.Data, "live.json"))
	if err != nil || !strings.Contains(string(raw), "Checkout") {
		t.Fatal("missing index", err)
	}
	for _, word := range []string{"private-body", "secret.go", "outside.go", "tests/no.go", "src/.env", "return "} {
		if strings.Contains(string(raw), word) {
			t.Fatal("retained forbidden data", word)
		}
	}
	if source.calls != 1 {
		t.Fatal("GET refreshed the index")
	}
	source.err = errors.New("upstream-sensitive")
	if err := e.Reindex(t.Context(), repo); err == nil || strings.Contains(err.Error(), "upstream-sensitive") {
		t.Fatal(err)
	}
	e.Close()
	other, err := Open(e.cfg, source, &agent.Client{}, agent.Test)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	k, err = other.SearchKnowledge(repo, "Checkout", "files", 1)
	if err != nil || !k.Indexed || k.FileMatches != 1 || source.calls != 2 {
		t.Fatal(k, err)
	}
	other.cfg.Repos[0].Paths = []string{"src/app.ts"}
	k, err = other.SearchKnowledge(repo, "", "files", 1)
	if err != nil || k.Indexed || k.FileCount != 0 {
		t.Fatal("stale index", k, err)
	}
	other.cfg.Disabled = []string{repo}
	if err := other.Reindex(t.Context(), repo); err == nil {
		t.Fatal("disabled repository indexed")
	}
	if _, err := other.SearchKnowledge(repo, "", "all", 1); err == nil || source.calls != 2 {
		t.Fatal("disabled repository read")
	}
}

func TestKnowledgeHistoryAndPagination(t *testing.T) {
	e, _ := knowledgeEngine(t)
	const repo = "org/project"
	for i := 0; i < 13; i++ {
		if err := e.Create(repo, fmt.Sprintf("Order %d", i), "private-body"); err != nil {
			t.Fatal(err)
		}
	}
	task := e.db.Tasks[0]
	// The substring 12 must not pick up unrelated opaque task IDs.
	e.db.Tasks[1].ID = "12ea1234bcde9900"
	task.Number, task.PR, task.Archived = 17, "https://invalid.example/incorrect", true
	task.Files = []string{"src/cart.ts"}
	task.fail("Docker test failed private-body")
	k, err := e.SearchKnowledge(repo, "Order", "tasks", 2)
	if err != nil || k.Pages != 2 || k.HistoryMatches != 13 || len(k.History) != 1 {
		t.Fatal(k, err)
	}
	for kind, term := range map[string]string{"failures": "测试失败 cart", "prs": "#17 order", "all": "Order 12"} {
		k, err = e.SearchKnowledge(repo, term, kind, 1)
		if err != nil || k.HistoryMatches != 1 || k.History[0].URL != "https://github.com/org/project/pull/17" || !k.History[0].Archived || len(k.History[0].Files) != 1 {
			t.Fatal(k, err)
		}
		raw, _ := json.Marshal(k)
		if strings.Contains(string(raw), "private-body") || strings.Contains(string(raw), "invalid.example") {
			t.Fatal("private history fields exposed")
		}
	}
	for _, bad := range []string{"a b c d e f g h i", strings.Repeat("字", 121), "one\ntwo"} {
		if _, err = e.SearchKnowledge(repo, bad, "all", 1); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	k, err = e.SearchKnowledge(repo, "#1", "prs", 1)
	if err != nil || k.HistoryMatches != 0 {
		t.Fatal("partial PR number matched", k, err)
	}
	k, err = e.SearchKnowledge(repo, "12ea1234", "tasks", 1)
	if err != nil || k.HistoryMatches != 1 || k.History[0].ID != e.db.Tasks[1].ID {
		t.Fatal("task prefix mismatch", k, err)
	}
	// A mixed historical patch is now hidden as a whole. Filtering only
	// its filenames would still let search reveal its title and PR number.
	task.Files = []string{"src/cart.ts", "src/secret.txt", "other/data"}
	for kind, term := range map[string]string{"failures": "测试失败 cart", "prs": "#17 order", "all": "Order 12", "tasks": task.ID} {
		if k, err = e.SearchKnowledge(repo, term, kind, 1); err != nil || k.HistoryMatches != 0 || len(k.History) != 0 {
			t.Fatal("mixed-scope task matched", kind, err)
		}
	}
	if k, err = e.SearchKnowledge(repo, "Order", "tasks", 1); err != nil || k.HistoryMatches != 12 || k.Pages != 1 {
		t.Fatal("mixed-scope task contributed to page count", err)
	}
}

func TestKnowledgeGatesAndBudgets(t *testing.T) {
	e, s := knowledgeEngine(t)
	const repo = "org/project"
	s.started, s.release = make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- e.Reindex(t.Context(), repo) }()
	<-s.started
	if err := e.Reindex(t.Context(), repo); err == nil {
		t.Fatal("duplicate build accepted")
	}
	e.mu.Lock()
	e.cfg.Disabled = []string{repo}
	e.mu.Unlock()
	close(s.release)
	if err := <-result; err == nil || len(e.db.Knowledge) != 0 {
		t.Fatal("disabled during scan")
	}
	cfg := e.configuration()
	for i := 0; i < 1600; i++ {
		s.snap.Files[fmt.Sprintf("src/%04d.js", i)] = strings.Repeat("const record = 1;\n", symbolLimit+2)
	}
	index, err := buildIndex(t.Context(), cfg.Repos[0], s.snap)
	if err != nil || !index.Truncated || len(index.Files) >= indexFileLimit || len(index.Files[0].Symbols) != symbolLimit {
		t.Fatal(err)
	}
	if err := validateKnowledge(map[string]RepoIndex{repo: index}); err != nil {
		t.Fatal(err)
	}
	index.Files[0].Path = "../escape"
	if err := validateKnowledge(map[string]RepoIndex{repo: index}); err == nil {
		t.Fatal("invalid index accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := buildIndex(ctx, cfg.Repos[0], s.snap); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled scan proceeded", err)
	}
}
