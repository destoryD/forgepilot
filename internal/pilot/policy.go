package pilot

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

func safeName(p string) bool {
	if !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00\n\r\t") || p == "." || len(p) > 512 {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(p), "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.TrimSpace(part) != part || strings.Contains(part, "secret") || strings.Contains(part, "credential") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.Contains(part, "id_rsa") {
			return false
		}
		switch part {
		case "dockerfile", "makefile", "jenkinsfile", "codeowners", "node_modules", "vendor", "go.mod", "go.sum", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "cargo.toml", "cargo.lock", "pyproject.toml", "requirements.txt":
			return false
		}
	}
	return true
}
func allowed(r Repo, p string) bool {
	if !safeName(p) || excluded(r, p) {
		return false
	}
	for _, scope := range r.Paths {
		if pathMatches(scope, p) {
			return true
		}
	}
	return false
}
func names(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
func lines(s string) []string {
	if s == "" {
		return nil
	}
	rows := strings.SplitAfter(strings.TrimSuffix(s, "\n")+"\n", "\n")
	return rows[:len(rows)-1] // discard the separator's empty tail, preserving actual blank lines
}

// changes uses an LCS over the changed middle only. Very large replacements
// are rejected conservatively instead of allocating an unbounded matrix.
func changes(a, b string) (int, string) {
	x, y := lines(a), lines(b)
	start := 0
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		start++
		x = x[1:]
		y = y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x = x[:len(x)-1]
		y = y[:len(y)-1]
	}
	if (len(x)+1)*(len(y)+1) > 2_000_000 {
		return 1 << 30, ""
	}
	d := make([]int, (len(x)+1)*(len(y)+1))
	w := len(y) + 1
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			k := i*w + j
			if x[i] == y[j] {
				d[k] = 1 + d[k+w+1]
			} else {
				d[k] = max(d[k+w], d[k+1])
			}
		}
	}
	var buf strings.Builder
	fmt.Fprintf(&buf, "@@ -%d,%d +%d,%d @@\n", start+1, len(x), start+1, len(y))
	for i, j := 0, 0; i < len(x) || j < len(y); {
		k := i*w + j
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			buf.WriteString(" " + x[i])
			i++
			j++
		case i < len(x) && (j == len(y) || d[k+w] >= d[k+1]):
			buf.WriteString("-" + x[i])
			i++
		default:
			buf.WriteString("+" + y[j])
			j++
		}
	}
	if strings.HasSuffix(a, "\n") != strings.HasSuffix(b, "\n") && len(x)+len(y) == 0 {
		return 1, "[end of file newline changed]\n"
	}
	return len(x) + len(y) - 2*d[0], buf.String()
}
func checkPatch(c Config, r Repo, base, patch map[string]string) (string, error) {
	diff, _, err := measurePatch(c, r, base, patch, "")
	return diff, err
}

// Return the line count with the exact diff. Publication can recheck a hot
// policy change without re-running the diff algorithm under the scheduler lock.
func measurePatch(c Config, r Repo, base, patch map[string]string, reviewed string) (string, int, error) {
	limits := c.effectivePolicy(r.Name)
	if len(patch) == 0 || len(patch) > limits.Files {
		return "", 0, errors.New("补丁为空或文件数量超限")
	}
	var buf, legacy strings.Builder
	total := 0
	for _, p := range names(patch) {
		s := patch[p]
		if !allowed(r, p) {
			return "", 0, errors.New("补丁包含不在当前授权范围内的文件")
		}
		for other := range patch {
			if treeConflict(p, other) {
				return "", 0, errors.New("补丁将同一路径同时用作文件与目录")
			}
		}
		if len(s) > 1<<20 || strings.TrimSpace(s) == "" || strings.ContainsRune(s, 0) || !utf8.ValidString(s) || base[p] == s {
			return "", 0, fmt.Errorf("文件超出授权范围、内容无效或无改动: %s", clip(p, 160))
		}
		n, diff := changes(base[p], s)
		total += n
		if total > limits.Lines {
			return "", 0, fmt.Errorf("改动超出 %d 行限制", limits.Lines)
		}
		fmt.Fprintf(&buf, "--- a/%s\n+++ b/%s\n%s", p, p, diff)
		if reviewed != "" {
			// Through 1.14, additions to empty files included one synthetic
			// trailing line. Accept only the exact original rendered bytes,
			// never a normalized or partly modified approval. The underlying
			// publication digest and current file/line limits remain mandatory.
			if base[p] == "" {
				_, body, _ := strings.Cut(diff, "\n")
				diff = fmt.Sprintf("@@ -1,0 +1,%d @@\n%s+", n+1, body)
			}
			fmt.Fprintf(&legacy, "--- a/%s\n+++ b/%s\n%s", p, p, diff)
		}
	}
	if buf.Len() > 256<<10 {
		return "", 0, errors.New("补丁内容过长，无法完整审阅，请缩小改动范围")
	}
	if reviewed != "" && legacy.Len() <= 256<<10 && legacy.String() == reviewed {
		return reviewed, total, nil
	}
	return buf.String(), total, nil
}
