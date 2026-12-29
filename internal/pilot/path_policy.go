package pilot

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode"

	"forgepilot/internal/forge"
)

const maxPathExclusions = 128

func (e *Engine) statusForPaths(ctx context.Context, r Repo, number int) (forge.Status, error) {
	if f, ok := e.forge.(interface {
		StatusForPaths(context.Context, string, int, func(string) bool) (forge.Status, error)
	}); ok {
		return f.StatusForPaths(ctx, r.Name, number, func(p string) bool { return allowed(r, p) })
	}
	return e.forge.Status(ctx, r.Name, number)
}

func pathMatches(rule, name string) bool {
	return rule == name || strings.HasSuffix(rule, "/") && strings.HasPrefix(name, rule)
}

func excluded(r Repo, name string) bool {
	for _, rule := range r.ExcludePaths {
		if pathMatches(rule, name) {
			return true
		}
	}
	return false
}

// Free text is not a path list. Catch literal references in external
// descriptions or diagnostics without treating a single-letter file name
// as a substring of every word. This is not a general secret detector.
func namesExcludedPath(r Repo, text string) bool {
	for _, rule := range r.ExcludePaths {
		if !strings.Contains(text, rule) {
			continue
		}
		if strings.ContainsAny(rule, "/. ") {
			return true
		}
		for _, word := range strings.FieldsFunc(text, func(ch rune) bool {
			return !unicode.IsLetter(ch) && !unicode.IsNumber(ch) && ch != '_' && ch != '-'
		}) {
			if word == rule {
				return true
			}
		}
	}
	return false
}

// Exclusions may also protect otherwise read-only test dependencies. Unlike
// editable paths they may name a manifest, dotfile or sensitive directory.
func validPathRule(rule string) bool {
	name := strings.TrimSuffix(rule, "/")
	if len(name) > 512 || !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) ||
		strings.ContainsAny(name, "\\:*?[]{}\"<>|") || strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > 255 || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") {
			return false
		}
	}
	return true
}

func validateRepoPaths(r Repo) error {
	if len(r.ExcludePaths) > maxPathExclusions {
		return errors.New("每个仓库最多排除 128 个路径")
	}
	seen := make(map[string]bool, len(r.ExcludePaths))
	for _, rule := range r.ExcludePaths {
		if !validPathRule(rule) || seen[rule] {
			return errors.New("排除路径应为不重复的相对路径，不允许通配符或路径穿越")
		}
		seen[rule] = true
	}
	remaining := false
	for _, rule := range r.Paths {
		if !validPathRule(rule) || !safeName(strings.TrimSuffix(rule, "/")) {
			return errors.New("仓库允许路径无效")
		}
		if !excluded(r, rule) {
			remaining = true
		}
	}
	if !remaining && len(r.ExcludePaths) > 0 {
		return errors.New("排除规则覆盖了全部允许路径")
	}
	return nil
}

// The forge may cache/share an immutable snapshot. Filter a fresh map before
// passing it on to scanners, the local test runner, or any model adapter.
func (e *Engine) repositorySnapshot(ctx context.Context, r Repo) (forge.Snapshot, error) {
	snap, err := e.forge.Snapshot(ctx, r.Name, r.Base)
	if err != nil {
		return forge.Snapshot{}, err
	}
	if len(r.ExcludePaths) == 0 {
		return snap, nil
	}
	files := make(map[string]string, len(snap.Files))
	for p, s := range snap.Files {
		if err := ctx.Err(); err != nil {
			return forge.Snapshot{}, err
		}
		if !excluded(r, p) {
			files[p] = s
		}
	}
	snap.Files = files
	return snap, nil
}

// Keep the denylist itself private. Send only approved file contents and
// positive scopes that are not entirely shadowed by an exclusion.
func modelContext(r Repo, files map[string]string) (map[string]string, []string) {
	visible := make(map[string]string)
	for name, body := range files {
		if allowed(r, name) {
			visible[name] = body
		}
	}
	var scopes []string
	for _, rule := range r.Paths {
		if !excluded(r, rule) {
			scopes = append(scopes, rule)
		}
	}
	return visible, scopes
}
