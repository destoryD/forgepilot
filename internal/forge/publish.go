package forge

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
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
	// must be the SHA returned by the previous successful Publish.
	ExpectedHead string
	// Persist both fields before sending requests, including across restarts.
	// A zero ExpectedPR denotes first publication or a legacy journal entry.
	ExpectedPR int
	PreparedAt time.Time
	// Original contains the snapshot whose bytes the worker reviewed.
	Original map[string]string
	// Complete desired changes relative to BaseSHA. No file deletions.
	Changes map[string]string
}

type Pull struct {
	Number       int
	URL, HeadSHA string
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

func (r pullResult) summary() Pull {
	return Pull{Number: r.Number, URL: r.URL, HeadSHA: r.Head.SHA}
}

func (r pullResult) matches(p Publication) bool {
	return r.State == "open" && !r.Merged && r.Number > 0 && r.URL != "" &&
		(p.ExpectedPR == 0 || r.Number == p.ExpectedPR) &&
		r.Base.Ref == p.Base && (r.Base.Repo.FullName == "" || strings.EqualFold(r.Base.Repo.FullName, p.Repo)) &&
		strings.EqualFold(r.Head.Repo.FullName, p.Repo) && r.Head.Ref == p.Branch && objectID.MatchString(r.Head.SHA)
}

type gitCommit struct {
	SHA, Message string
	Tree         struct{ SHA string }
	Parents      []struct{ SHA string }
}

func (c *Client) commit(ctx context.Context, repo, sha string) (gitCommit, error) {
	var v gitCommit
	err := c.api(ctx, "GET", "/repos/"+repo+"/git/commits/"+sha, nil, &v)
	if err == nil && (v.SHA != sha || !objectID.MatchString(v.Tree.SHA)) {
		err = errors.New("invalid Git commit response")
	}
	return v, err
}

// Validate modes before replacing content. GitHub's create-tree endpoint
// otherwise lets a blob replace an entire directory.
func (c *Client) patchedTree(ctx context.Context, p Publication) (string, error) {
	base, err := c.commit(ctx, p.Repo, p.BaseSHA)
	if err != nil {
		return "", err
	}
	var source struct {
		Truncated bool
		SHA       string
		Tree      []struct{ Path, Mode, SHA string }
	}
	root := "/repos/" + p.Repo + "/git/trees"
	if err = c.api(ctx, "GET", root+"/"+base.Tree.SHA+"?recursive=1", nil, &source); err != nil {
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
	if err = c.api(ctx, "POST", root, map[string]any{"base_tree": base.Tree.SHA, "tree": entries}, &tree); err != nil {
		return "", err
	}
	if !objectID.MatchString(tree.SHA) || tree.SHA == base.Tree.SHA {
		return "", errors.New("empty patch or invalid Git tree")
	}
	return tree.SHA, nil
}

func (c *Client) existingPR(ctx context.Context, p Publication) (*pullResult, error) {
	owner, _, _ := strings.Cut(p.Repo, "/")
	query := url.Values{"head": {owner + ":" + p.Branch}, "state": {"all"}, "per_page": {"2"}}
	var list []pullResult
	if err := c.api(ctx, "GET", "/repos/"+p.Repo+"/pulls?"+query.Encode(), nil, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		if p.ExpectedHead != "" {
			return nil, conflict("tracked pull request no longer available")
		}
		return nil, nil
	}
	r := list[0]
	if len(list) != 1 || !r.matches(p) {
		return nil, conflict("branch has closed, ambiguous, or retargeted pull request")
	}
	return &r, nil
}

func validatePublication(p Publication) error {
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

func (c *Client) checkBase(ctx context.Context, p Publication) error {
	base, err := c.resolve(ctx, p.Repo, p.Base)
	if err != nil {
		return err
	}
	if base != p.BaseSHA {
		return ErrBaseChanged
	}
	return nil
}

// Publish uses a deterministic task branch and a non-forced ref update. We
// compare and re-use a previous commit after interrupted publication only when
// its tree, marker and parent(s) all match what we were about to push.
func (c *Client) Publish(ctx context.Context, p Publication) (Pull, error) {
	if err := validatePublication(p); err != nil {
		return Pull{}, err
	}
	pr, err := c.existingPR(ctx, p)
	if err != nil {
		return Pull{}, err
	}
	actual, err := c.resolve(ctx, p.Repo, p.Branch)
	if errors.Is(err, notFound) {
		actual = ""
	} else if err != nil {
		return Pull{}, err
	}
	if actual == "" && p.ExpectedHead != "" {
		return Pull{}, conflict("tracked branch no longer available")
	}
	if pr != nil && pr.Head.SHA != actual {
		return Pull{}, errors.New("pull request head not synchronized with branch")
	}
	tree, err := c.patchedTree(ctx, p)
	if err != nil {
		return Pull{}, err
	}
	parents := []string{p.BaseSHA}
	if p.ExpectedHead != "" {
		parents = []string{p.ExpectedHead, p.BaseSHA}
	}
	message := p.Title + "\n\nForgePilot-Branch: " + p.Branch
	next := ""
	if actual != "" {
		tip, err := c.commit(ctx, p.Repo, actual)
		if err != nil {
			return Pull{}, err
		}
		if actual != p.ExpectedHead {
			identical := tip.Tree.SHA == tree && tip.Message == message && len(tip.Parents) == len(parents)
			for i, parent := range tip.Parents {
				identical = identical && parent.SHA == parents[i]
			}
			if !identical {
				return Pull{}, conflict("unexpected branch edit; refusing to overwrite")
			}
			next = actual
		} else if !strings.HasSuffix(tip.Message, "\n\nForgePilot-Branch: "+p.Branch) {
			return Pull{}, conflict("tracked commit does not belong to this task branch")
		} else if tip.Tree.SHA == tree {
			return Pull{}, ErrNoProgress
		}
	}
	root := "/repos/" + p.Repo
	if next == "" {
		if err = c.checkBase(ctx, p); err != nil {
			return Pull{}, err
		}
		// A second parent records the fresh base used to rebuild the entire patch.
		// The previous PR tip is always first so PATCH remains a fast-forward.
		var created struct{ SHA string }
		data := commitData(p, message, tree, parents)
		if err = c.api(ctx, "POST", root+"/git/commits", data, &created); err != nil {
			return Pull{}, err
		}
		if !objectID.MatchString(created.SHA) {
			return Pull{}, errors.New("invalid commit SHA")
		}
		next = created.SHA
		if err = c.checkBase(ctx, p); err != nil {
			return Pull{}, err
		}
		if actual == "" {
			if err := c.api(ctx, "POST", root+"/git/refs", map[string]string{"ref": "refs/heads/" + p.Branch, "sha": next}, nil); err != nil {
				return Pull{}, err
			}
		} else {
			latest, err := c.existingPR(ctx, p)
			if err != nil {
				return Pull{}, err
			}
			if latest == nil || pr == nil || latest.Number != pr.Number || latest.Head.SHA != p.ExpectedHead {
				return Pull{}, conflict("pull request moved before update")
			}
			if tip, err := c.resolve(ctx, p.Repo, p.Branch); err != nil {
				return Pull{}, err
			} else if tip != p.ExpectedHead {
				return Pull{}, conflict("branch moved before update")
			}
			if err = c.api(ctx, "PATCH", root+"/git/refs/heads/"+p.Branch, map[string]any{"force": false, "sha": next}, nil); err != nil {
				return Pull{}, err
			}
		}
	}
	return c.finishPR(ctx, p, next, pr)
}

func (c *Client) finishPR(ctx context.Context, p Publication, next string, pr *pullResult) (Pull, error) {
	root := "/repos/" + p.Repo + "/pulls"
	var result pullResult
	if pr == nil {
		// Reconcile a concurrent create or close before posting another PR.
		latest, err := c.existingPR(ctx, p)
		if err != nil {
			return Pull{}, err
		}
		pr = latest
	}
	if pr == nil {
		if err := c.checkBase(ctx, p); err != nil {
			if errors.Is(err, ErrBaseChanged) {
				// Keep the journal for this pushed branch. Rebuilding a fresh
				// patch with no knowledge of that branch would lose ownership.
				return Pull{}, conflict("base advanced after branch creation; inspect unpublished branch")
			}
			return Pull{}, err
		}
		if tip, err := c.resolve(ctx, p.Repo, p.Branch); err != nil {
			return Pull{}, err
		} else if tip != next {
			return Pull{}, conflict("branch moved before creating draft")
		}
		data := map[string]any{"head": p.Branch, "base": p.Base, "title": p.Title, "body": managedBody(p, "", next), "draft": true}
		if err := c.api(ctx, "POST", root, data, &result); err != nil {
			return Pull{}, err
		}
		if result.Draft != nil && !*result.Draft {
			return Pull{}, conflict("unexpected non-draft pull request")
		}
	} else {
		// The ref PATCH and the PR PATCH are separate writes. After the first
		// write succeeds, retrying must still complete the second one, even if
		// the base has since advanced. Never regenerate or push code here.
		if pr.Head.SHA != next {
			latest, err := c.existingPR(ctx, p)
			if err != nil {
				return Pull{}, err
			}
			if latest == nil || latest.Number != pr.Number {
				return Pull{}, conflict("pull request changed after branch update")
			}
			pr = latest
		}
		if pr.Head.SHA != next {
			return Pull{}, errors.New("pull request head not synchronized with branch")
		}
		if p.ExpectedHead == "" {
			return pr.summary(), nil
		}
		body := managedBody(p, pr.Body, next)
		if body == pr.Body {
			return pr.summary(), nil
		}
		if err := c.api(ctx, "PATCH", fmt.Sprintf("%s/%d", root, pr.Number), map[string]string{"body": body}, &result); err != nil {
			return Pull{}, err
		}
	}
	if !result.matches(p) || result.Head.SHA != next || (pr != nil && pr.Number != result.Number) {
		return Pull{}, conflict("pull request moved or closed; verify before retry")
	}
	return result.summary(), nil
}
