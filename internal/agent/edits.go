package agent

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

type edit struct {
	Path   string  `json:"path"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type span struct {
	start, end int
	after      string
}

var errEditCount = errors.New("expected 1 to 64 edits")

// Match against the original snapshot, never the result of another edit.
// Reject the entire proposal if any match is ambiguous, stale or overlapping.
func apply(files, excerpts map[string]string, edits []edit) (map[string]string, error) {
	if len(edits) < 1 || len(edits) > 64 {
		return nil, errEditCount
	}
	groups := make(map[string][]span)
	for _, e := range edits {
		if !visible(e.Path) || e.Before == nil || e.After == nil || !text(*e.Before) || !text(*e.After) {
			return nil, fmt.Errorf("invalid edit path or content")
		}
		before, after := *e.Before, *e.After
		if before == after {
			return nil, fmt.Errorf("unchanged edit in %s", e.Path)
		}
		src, exists := files[e.Path]
		start := 0
		if !exists {
			if before != "" || len(groups[e.Path]) > 0 {
				return nil, fmt.Errorf("invalid new file edit in %s", e.Path)
			}
		} else {
			excerpt, ok := excerpts[e.Path]
			start = strings.Index(src, before)
			if !ok || before == "" || start < 0 || !strings.Contains(excerpt, before) || start != strings.LastIndex(src, before) {
				return nil, fmt.Errorf("expected a unique visible match in %s", e.Path)
			}
		}
		groups[e.Path] = append(groups[e.Path], span{start, start + len(before), after})
	}
	if len(groups) > 50 {
		return nil, fmt.Errorf("proposal touches too many files")
	}
	changes := make(map[string]string)
	for name, ranges := range groups {
		sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
		src := files[name]
		var dst strings.Builder
		cursor := 0
		for _, r := range ranges {
			if cursor > r.start {
				return nil, fmt.Errorf("overlapping edits in %s", name)
			}
			dst.WriteString(src[cursor:r.start])
			dst.WriteString(r.after)
			cursor = r.end
		}
		dst.WriteString(src[cursor:])
		if strings.TrimSpace(dst.String()) == "" || dst.String() == src {
			return nil, fmt.Errorf("empty or unchanged file %s", name)
		}
		changes[name] = dst.String()
	}
	return changes, nil
}
