package forge

// Preserve the pre-checkpoint protocol solely as a regression baseline for
// the original tests. It must not be available to production code.
import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

func (r pullResult) summary() Pull {
	return Pull{Number: r.Number, URL: r.URL, HeadSHA: r.Head.SHA}
}

func (r pullResult) matches(p Publication) bool {
	return r.State == "open" && !r.Merged && r.Number > 0 && r.URL != "" &&
		(p.ExpectedPR == 0 || r.Number == p.ExpectedPR) &&
		r.Base.Ref == p.Base && (r.Base.Repo.FullName == "" || strings.EqualFold(r.Base.Repo.FullName, p.Repo)) &&
		strings.EqualFold(r.Head.Repo.FullName, p.Repo) && r.Head.Ref == p.Branch && objectID.MatchString(r.Head.SHA)
}

func (c *Client) commit(ctx context.Context, repo, sha string) (gitCommit, error) {
	return readGitCommit(ctx, repo, sha, c.api)
}

func (c *Client) patchedTree(ctx context.Context, p Publication) (string, error) {
	return buildPatchedTree(ctx, p, c.api)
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
