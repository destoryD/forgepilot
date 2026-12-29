package forge

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrBaseChanged signals that a verified change must be rebuilt on a newer base.
var ErrBaseChanged = errors.New("base branch advanced; retry on latest snapshot")

// A correction that reproduces the published tree cannot fix the reported
// problem. Do not keep spending the model budget on the same correction.
var ErrNoProgress = errors.New("correction reproduces the current PR tree")

// ErrPublicationConflict needs an operator to reconcile remote changes. A
// blind retry must never adopt a different PR or overwrite somebody's work.
var ErrPublicationConflict = errors.New("GitHub publication requires manual reconciliation")

func conflict(reason string) error {
	return fmt.Errorf("%w: %s", ErrPublicationConflict, reason)
}

type Publication struct {
	Repo, Base, BaseSHA, Branch, Title, Body string
	// ExpectedHead is empty only when creating a new task. On a correction it
	// must be the SHA returned by the previous successful publication.
	ExpectedHead string
	// Persist both fields before sending requests, including across restarts.
	// A zero ExpectedPR denotes first publication or a legacy journal entry.
	ExpectedPR int
	PreparedAt time.Time
	// Original contains the snapshot whose bytes the worker reviewed.
	Original map[string]string
	// Complete desired changes relative to BaseSHA. No file deletions.
	Changes map[string]string
	// Prior GitHub identities for a correction. Omit both when absent to
	// preserve the exact serialized journal and digest from pre-binding releases.
	ExpectedRepoID int64 `json:"ExpectedRepoID,omitempty"`
	ExpectedPRID   int64 `json:"ExpectedPRID,omitempty"`
}

type Pull struct {
	Number       int
	URL, HeadSHA string
	Terminal     string // verified closed or merged during tracked recovery
	RepoID, PRID int64  // GitHub database IDs, independent of names and numbers
}

type pullResult struct {
	Number     int
	URL        string `json:"html_url"`
	State      string
	Body       string
	Draft      *bool
	Merged     bool
	Mergeable  *bool
	Base, Head struct {
		SHA, Ref string
		Repo     struct {
			FullName string `json:"full_name"`
		}
	}
}

type gitCommit struct {
	SHA, Message string
	Tree         struct{ SHA string }
	Parents      []struct{ SHA string }
}

type gitRequest func(context.Context, string, string, any, any) error

func readGitCommit(ctx context.Context, repo, sha string, api gitRequest) (gitCommit, error) {
	var v gitCommit
	err := api(ctx, "GET", "/repos/"+repo+"/git/commits/"+sha, nil, &v)
	if err == nil && (v.SHA != sha || !objectID.MatchString(v.Tree.SHA)) {
		err = errors.New("invalid Git commit response")
	}
	return v, err
}

// Validate modes before replacing content. GitHub's create-tree endpoint
// otherwise lets a blob replace an entire directory.
func buildPatchedTree(ctx context.Context, p Publication, api gitRequest) (string, error) {
	base, err := readGitCommit(ctx, p.Repo, p.BaseSHA, api)
	if err != nil {
		return "", err
	}
	var source struct {
		Truncated bool
		SHA       string
		Tree      []struct{ Path, Mode, SHA string }
	}
	root := "/repos/" + p.Repo + "/git/trees"
	if err = api(ctx, "GET", root+"/"+base.Tree.SHA+"?recursive=1", nil, &source); err != nil {
		return "", err
	}
	if source.Truncated || source.Tree == nil || (source.SHA != "" && source.SHA != base.Tree.SHA) {
		return "", errors.New("incomplete or mismatched GitHub tree")
	}
	modes := map[string]string{}
	blobs := map[string]string{}
	spelling := map[string]string{}
	for _, e := range source.Tree {
		if _, duplicate := modes[e.Path]; duplicate || e.Path == "" || e.Mode == "" {
			return "", errors.New("invalid GitHub tree entry")
		}
		modes[e.Path] = e.Mode
		blobs[e.Path] = e.SHA
		key := strings.ToLower(e.Path)
		if prev, ok := spelling[key]; ok && prev != e.Path {
			return "", errors.New("ambiguous case-insensitive paths")
		}
		spelling[key] = e.Path
	}
	checkPath := func(name string) bool {
		key := strings.ToLower(name)
		prev, ok := spelling[key]
		spelling[key] = name
		return !ok || prev == name
	}
	paths := make([]string, 0, len(p.Changes))
	for name := range p.Changes {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	var entries []map[string]string
	for _, name := range paths {
		for i := strings.IndexByte(name, '/'); i >= 0; {
			prefix := name[:i]
			_, overlap := p.Changes[prefix]
			if mode := modes[prefix]; overlap || !checkPath(prefix) || (mode != "" && mode != "040000") {
				return "", errors.New("unsafe directory replacement")
			}
			off := strings.IndexByte(name[i+1:], '/')
			if off < 0 {
				break
			}
			i += off + 1
		}
		if !checkPath(name) {
			return "", errors.New("case-ambiguous patch path")
		}
		mode := modes[name]
		if mode == "" {
			if _, found := p.Original[name]; found {
				return "", errors.New("original file missing from Git tree")
			}
			mode = "100644"
		} else {
			// GitHub SHA-1 object naming. A skipped binary, credential or
			// export-substituted source must not look like a new file.
			old, ok := p.Original[name]
			id := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(old), old)))
			if !ok || fmt.Sprintf("%x", id) != blobs[name] {
				return "", errors.New("original file missing from snapshot or has different Git blob")
			}
		}
		if mode != "100644" && mode != "100755" {
			return "", errors.New("refusing to replace non-regular file")
		}
		entries = append(entries, map[string]string{"path": name, "mode": mode, "type": "blob", "content": p.Changes[name]})
	}
	var tree struct{ SHA string }
	if err = api(ctx, "POST", root, map[string]any{"base_tree": base.Tree.SHA, "tree": entries}, &tree); err != nil {
		return "", err
	}
	if !objectID.MatchString(tree.SHA) || tree.SHA == base.Tree.SHA {
		return "", errors.New("empty patch or invalid Git tree")
	}
	return tree.SHA, nil
}

func validatePublication(p Publication) error {
	if (p.ExpectedRepoID != 0 || p.ExpectedPRID != 0) && (p.ExpectedRepoID <= 0 || p.ExpectedPRID <= 0 || p.ExpectedPR <= 0) {
		return conflict("invalid correction identities")
	}
	if !validRepo(p.Repo) || !validBranch(p.Base) || !validBranch(p.Branch) || !strings.HasPrefix(p.Branch, "forgepilot/") || p.Base == p.Branch ||
		p.ExpectedPR < 0 || (p.ExpectedPR != 0 && p.ExpectedHead == "") || p.ExpectedHead == p.BaseSHA ||
		!objectID.MatchString(p.BaseSHA) || (p.ExpectedHead != "" && !objectID.MatchString(p.ExpectedHead)) || strings.TrimSpace(p.Title) == "" || strings.ContainsAny(p.Title, "\r\n") || len(p.Changes) == 0 {
		return errors.New("invalid GitHub publication")
	}
	if !safeText([]byte(p.Title)) || !safeText([]byte(p.Body)) {
		return errors.New("refusing unsafe pull request metadata")
	}
	var bytes int
	for name, s := range p.Changes {
		bytes += len(s)
		if bytes > maxText || !safePath(name) || !safeText([]byte(s)) {
			return errors.New("refusing unsafe or oversized patch")
		}
	}
	return nil
}

// managedBody replaces only an unchanged, generated section. Notes added by a
// maintainer, edited sections and pre-marker descriptions survive corrections.
// The head marker also recognizes a successful PATCH with a lost response.
func managedBody(p Publication, prior, head string) string {
	marker := func(sha string) string { return "<!-- ForgePilot " + p.Branch + " " + sha + " -->" }
	if p.Body == "" || strings.Contains(prior, marker(head)) {
		return prior
	}
	normalize := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	const delimiter = "\n<!-- /ForgePilot "
	footer := func(s string) string { return fmt.Sprintf("%x -->", sha256.Sum256([]byte(s))) }
	body := normalize(p.Body)
	section := marker(head) + "\n" + body + delimiter + footer(body)
	if prior == "" {
		return section
	}
	before, rest, found := strings.Cut(normalize(prior), marker(p.ExpectedHead)+"\n")
	if found {
		previous, tail, ok := strings.Cut(rest, delimiter)
		if ok {
			if after, unchanged := strings.CutPrefix(tail, footer(previous)); unchanged {
				return before + section + after
			}
		}
	}
	return section + "\n\n" + prior
}

// GitHub otherwise supplies the current time. Retrying a successful commit
// POST whose response was lost could then create distinct, dangling objects.
func commitData(p Publication, message, tree string, parents []string) map[string]any {
	data := map[string]any{"message": message, "parents": parents, "tree": tree}
	if !p.PreparedAt.IsZero() {
		identity := map[string]string{"name": "ForgePilot", "email": "automation@forgepilot.invalid", "date": p.PreparedAt.UTC().Format(time.RFC3339)}
		data["author"], data["committer"] = identity, identity
	}
	return data
}
