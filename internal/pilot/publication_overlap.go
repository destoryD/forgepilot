package pilot

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"forgepilot/internal/forge"
)

const (
	maxOverlapTasks = 8
	maxOverlapPaths = 5
)

// This is a view of local evidence, never a claim that the remote branch is
// unchanged. The user must be able to inspect every conflicting task.
type PublicationOverlap struct {
	Total    int           `json:"total"`
	Blocked  bool          `json:"blocked"`
	Hidden   bool          `json:"hidden,omitempty"`
	Revision string        `json:"revision,omitempty"`
	Items    []OverlapItem `json:"items"`
}

type OverlapItem struct {
	TaskID       string   `json:"task_id"`
	Kind         string   `json:"kind"`
	PR           int      `json:"pr_number,omitempty"`
	Shared       int      `json:"shared"`
	Paths        []string `json:"paths"`
	SamePatch    bool     `json:"same_patch,omitempty"`
	TreeConflict bool     `json:"tree_conflict,omitempty"`
}

type OverlapConfirmation struct {
	Revision  string
	Confirmed bool
}

var errOverlapChanged = errors.New("文件重叠情况或确认信息已变化，请刷新任务并重新核对")
var errOverlapBlocked = errors.New("存在尚不能放行的文件重叠，请先核对相关任务或退回当前补丁")
var errBusyPatch = errors.New("生成后发现其他任务正在修改相同文件或占用所需目录，已停止自动重试。请等待该任务结束，核对改动后再手动重试")

// Git paths are case-sensitive. A file blocks descendants, not names
// sharing just a textual prefix (e.g. src/gen and src/generator).
func treeConflict(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) < len(b) && b[len(a)] == '/' && strings.HasPrefix(b, a)
}

// Index only the current patch. Avoid comparing each of its 50 possible
// files with every published file while holding the scheduler lock.
type publicationPaths struct {
	files    map[string]string
	children map[string][]string
}

func indexPublicationPaths(files map[string]string) publicationPaths {
	p := publicationPaths{files: files, children: make(map[string][]string)}
	for name := range files {
		for i := strings.LastIndexByte(name, '/'); i >= 0; i = strings.LastIndexByte(name[:i], '/') {
			p.children[name[:i]] = append(p.children[name[:i]], name)
		}
	}
	return p
}

// Keep both sides of an in-progress PR correction. An abandoned proposal
// must not mask a previously published path or itself become an open PR.
func (p publicationPaths) intersect(pending map[string]string, other *Task) ([]string, bool) {
	var shared []string
	tree := false
	mark := func(name string) {
		// Expose only current paths, never a peer's descendants.
		if !slices.Contains(shared, name) {
			shared = append(shared, name)
		}
	}
	add := func(path string) {
		if _, ok := p.files[path]; ok {
			mark(path)
		}
		for _, child := range p.children[path] {
			tree = true
			mark(child)
		}
		for i := strings.LastIndexByte(path, '/'); i >= 0; i = strings.LastIndexByte(path[:i], '/') {
			if _, ok := p.files[path[:i]]; ok {
				tree = true
				mark(path[:i])
			}
		}
	}
	for path := range pending {
		add(path)
	}
	if other.Number > 0 && other.Status != "merged" && other.Status != "closed" {
		published := other.PathInfo.Published
		if len(published) == 0 {
			published = other.Files
		}
		for _, path := range published {
			add(path)
		}
	}
	slices.Sort(shared)
	return shared, tree
}

// Only local evidence for this exact repository and base is consulted. The
// claim lock also protects approval, the first durable journal and completion.
// An earlier authorized journal has priority, including uncertain writes.
// No new journal can pass through this gate behind its back.
func (e *Engine) publicationOverlapLocked(actor AccessEntry, t *Task, pub forge.Publication) *PublicationOverlap {
	if e.db.Mode != "live" || len(pub.Changes) == 0 {
		return nil
	}
	type evidence struct {
		ID, Kind, Head, Branch, Approval, Journal, Proof string
		Number                                           int
		Binding                                          PullIdentity
		Paths                                            []string
	}
	var records []evidence
	view := &PublicationOverlap{Items: []OverlapItem{}}
	checked := goalVisibility{}
	var paths publicationPaths
	for _, other := range e.db.Tasks {
		if other.ID == t.ID || !strings.EqualFold(other.Repo, t.Repo) || other.Base != t.Base {
			continue
		}
		pending, exists := e.db.Pending[other.ID]
		if !exists && (other.Number == 0 || other.Status == "merged" || other.Status == "closed") {
			continue
		}
		if paths.files == nil {
			paths = indexPublicationPaths(pub.Changes)
		}
		shared, tree := paths.intersect(pending.Changes, other)
		if len(shared) == 0 {
			continue
		}
		// GitHub treats repository names case-insensitively. Never expose a
		// differently spelled historical repo through an exact-name grant.
		if other.Repo != t.Repo || len(other.ID) != 16 || strings.Trim(other.ID, "0123456789abcdef") != "" ||
			e.hideTaskContent(other, checked) || slices.ContainsFunc(shared, func(p string) bool {
			return attemptSensitive.MatchString(p) || e.containsModelCredential(p)
		}) {
			view.Blocked, view.Hidden = true, true
			continue
		}
		view.Total++
		if view.Total > maxOverlapTasks {
			view.Blocked = true
			continue
		}
		item := OverlapItem{TaskID: other.ID, Kind: "pull", PR: other.Number, Shared: len(shared), Paths: shared[:min(maxOverlapPaths, len(shared))]}
		if tree {
			item.TreeConflict, view.Blocked = true, true
		}
		if exists {
			if other.Status == "awaiting_approval" {
				item.Kind = "approval"
			} else {
				item.Kind = "publishing"
				view.Blocked = true
			}
			item.SamePatch = pub.BaseSHA != "" && pub.BaseSHA == pending.BaseSHA && maps.Equal(pub.Original, pending.Original) && maps.Equal(pub.Changes, pending.Changes)
			if item.SamePatch {
				view.Blocked = true
			}
		}
		view.Items = append(view.Items, item)
		records = append(records, evidence{other.ID, item.Kind, other.Head, other.Branch, other.ApprovalID, other.JournalDigest,
			e.db.Proofs[other.ID].Stage, other.Number, e.db.Bindings[other.ID], shared})
	}
	if !view.Hidden && view.Total == 0 {
		return nil
	}
	if !view.Blocked && (actor.Role == "admin" || actor.Role == "approver") && actor.AllowsRepo(t.Repo) &&
		t.Status == "awaiting_approval" && !e.db.needsReview() && !e.disabled(t.Repo) && e.fault == nil {
		// Include all matching paths, not just the short UI preview. The
		// additional consent must never outlive a restart or a changed PR.
		view.Revision = digest([]any{e.started, e.revision(), actor.ID, t.ID, t.ApprovalID, t.JournalDigest, records})
	}
	return view
}

func (e *Engine) overlapDetailLocked(actor AccessEntry, t *Task) *PublicationOverlap {
	if t.Status != "awaiting_approval" || e.db.Mode != "live" || e.hideTaskContent(t, nil) || e.db.needsReview() || e.disabled(t.Repo) {
		return nil
	}
	return e.publicationOverlapLocked(actor, t, e.db.Pending[t.ID])
}

func (v *PublicationOverlap) confirm(input OverlapConfirmation) error {
	if v == nil {
		if input.Confirmed || input.Revision != "" {
			return errOverlapChanged
		}
		return nil
	}
	if v.Blocked {
		return errOverlapBlocked
	}
	if !input.Confirmed || v.Revision == "" || input.Revision != v.Revision {
		return errOverlapChanged
	}
	return nil
}
