package forge

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// ErrBaseChanged signals that a verified change must be rebuilt on a newer base.
var ErrBaseChanged = errors.New("base branch advanced; retry on latest snapshot")

type Publication struct {
	Repo, Base, BaseSHA, Branch, Title, Body string
	// ExpectedHead is empty only when creating a new task. On a correction it
	// must be the SHA returned by the previous successful Publish.
	ExpectedHead string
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
		Tree      []struct{ Path, Mode, SHA string }
	}
	root := "/repos/" + p.Repo + "/git/trees"
	if err = c.api(ctx, "GET", root+"/"+base.Tree.SHA+"?recursive=1", nil, &source); err != nil {
		return "", err
	}
	if source.Truncated {
		return "", errors.New("repository tree truncated by GitHub")
	}
	modes := map[string]string{}
	blobs := map[string]string{}
	spelling := map[string]string{}
	for _, e := range source.Tree {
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
			return nil, errors.New("tracked pull request no longer available")
		}
		return nil, nil
	}
	r := list[0]
	if len(list) != 1 || r.State != "open" || r.Base.Ref != p.Base || !strings.EqualFold(r.Head.Repo.FullName, p.Repo) || r.Head.Ref != p.Branch {
		return nil, errors.New("branch has closed, ambiguous, or retargeted pull request")
	}
	return &r, nil
}

func validatePublication(p Publication) error {
	if !validRepo(p.Repo) || !validBranch(p.Base) || !validBranch(p.Branch) || !strings.HasPrefix(p.Branch, "forgepilot/") || p.Base == p.Branch ||
		!objectID.MatchString(p.BaseSHA) || (p.ExpectedHead != "" && !objectID.MatchString(p.ExpectedHead)) || strings.TrimSpace(p.Title) == "" || strings.ContainsAny(p.Title, "\r\n") || len(p.Changes) == 0 {
		return errors.New("invalid GitHub publication")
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
	if (pr != nil && pr.Head.SHA != actual) || (actual == "" && p.ExpectedHead != "") {
		return Pull{}, errors.New("branch changed during publication")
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
				return Pull{}, errors.New("unexpected branch edit; refusing to overwrite")
			}
			next = actual
		} else if tip.Tree.SHA == tree {
			next = actual
		}
	}
	base, err := c.resolve(ctx, p.Repo, p.Base)
	if err != nil {
		return Pull{}, err
	}
	if base != p.BaseSHA {
		return Pull{}, ErrBaseChanged
	}
	root := "/repos/" + p.Repo
	if next == "" {
		// A second parent records the fresh base used to rebuild the entire patch.
		// The previous PR tip is always first so PATCH remains a fast-forward.
		var created struct{ SHA string }
		data := map[string]any{"message": message, "parents": parents, "tree": tree}
		if err = c.api(ctx, "POST", root+"/git/commits", data, &created); err != nil {
			return Pull{}, err
		}
		if !objectID.MatchString(created.SHA) {
			return Pull{}, errors.New("invalid commit SHA")
		}
		next = created.SHA
		if actual == "" {
			err = c.api(ctx, "POST", root+"/git/refs", map[string]string{"ref": "refs/heads/" + p.Branch, "sha": next}, nil)
		} else {
			if tip, err := c.resolve(ctx, p.Repo, p.Branch); err != nil || tip != p.ExpectedHead {
				return Pull{}, errors.New("branch moved before update")
			}
			err = c.api(ctx, "PATCH", root+"/git/refs/heads/"+p.Branch, map[string]any{"force": false, "sha": next}, nil)
		}
		if err != nil {
			return Pull{}, err
		}
	}
	if pr == nil {
		pr = &pullResult{}
		data := map[string]any{"head": p.Branch, "base": p.Base, "title": p.Title, "body": p.Body, "draft": true}
		if err = c.api(ctx, "POST", root+"/pulls", data, pr); err != nil {
			return Pull{}, err
		}
	} else if pr.Head.SHA != next {
		err = c.api(ctx, "PATCH", fmt.Sprintf("%s/pulls/%d", root, pr.Number), map[string]string{"body": p.Body}, pr)
		if err != nil {
			return Pull{}, err
		}
	}
	if pr.Head.SHA != next || pr.Number <= 0 || pr.URL == "" || pr.State != "open" {
		return Pull{}, errors.New("pull request moved or closed; verify before retry")
	}
	return pr.summary(), nil
}
