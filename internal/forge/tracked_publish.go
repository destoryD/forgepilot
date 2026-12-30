package forge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

func trackedCommitData(p Publication) (string, []string) {
	message := p.Title + "\n\nForgePilot-Branch: " + p.Branch
	parents := []string{p.BaseSHA}
	if p.ExpectedHead != "" {
		parents = []string{p.ExpectedHead, p.BaseSHA}
	}
	return message, parents
}

// The expected SHA comes from our successful GitHub commit creation, saved
// before any ref update. Matching a tree, author name or message alone is
// insufficient: multiple different commits can carry the same metadata.
func (c *Client) verifyTrackedCommit(ctx context.Context, p Publication, q PublicationProof) error {
	tip, err := readGitCommit(ctx, p.Repo, q.HeadSHA, c.trackedAPI)
	if err != nil {
		return err
	}
	msg, parents := trackedCommitData(p)
	if tip.Tree.SHA != q.TreeSHA || tip.Message != msg || len(tip.Parents) != len(parents) {
		return conflict("tracked commit mismatch")
	}
	for i, v := range parents {
		if tip.Parents[i].SHA != v {
			return conflict("tracked commit parent mismatch")
		}
	}
	return nil
}

func checkpointPublication(ctx context.Context, p Publication, old, next PublicationProof, save func(PublicationProof) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if save == nil || !old.CanAdvance(next) || next.Validate(p) != nil {
		return conflict("cannot advance publication checkpoint")
	}
	if err := save(next); err != nil {
		return err
	}
	return ctx.Err()
}

// PublishTracked separates object creation, the branch update and the final
// PR write. Re-entry with a create/patch checkpoint is read-only for the repo,
// including when a prior request may never have reached GitHub.
func (c *Client) PublishTracked(ctx context.Context, p Publication, q PublicationProof, checkpoint func(PublicationProof) error) (Pull, error) {
	fresh := q == (PublicationProof{})
	if err := validatePublication(p); err != nil {
		return Pull{}, err
	}
	if p.PreparedAt.IsZero() || p.Body == "" || (p.ExpectedHead != "") != (p.ExpectedPR > 0) || !fresh && q.Validate(p) != nil {
		return Pull{}, conflict("incomplete or mismatched publication intent")
	}
	if checkpoint == nil && (fresh || q.Stage == "ref") {
		return Pull{}, conflict("missing durable publication checkpoint")
	}
	repoID, err := c.trackedRepoID(ctx, p)
	if err != nil {
		return Pull{}, err
	}
	if !fresh && q.RepoID != repoID {
		return Pull{}, conflict("repository identity changed")
	}
	if q.Stage == "create" || q.Stage == "patch" {
		return c.readTrackedResult(ctx, p, q, nil)
	}
	author, err := c.trackedAuthor(ctx)
	if err != nil {
		return Pull{}, err
	}
	if fresh {
		next := PublicationProof{Stage: "ref", Digest: publicationDigest(p), RepoID: repoID, AuthorID: author.ID, AuthorType: author.Type}
		if err = c.prepareTrackedCommit(ctx, p, &next); err != nil {
			return Pull{}, err
		}
		if err = checkpointPublication(ctx, p, q, next, checkpoint); err != nil {
			return Pull{}, err
		}
		q = next
	} else {
		if q.AuthorID != author.ID || q.AuthorType != author.Type {
			return Pull{}, conflict("publishing account changed")
		}
		if err = c.verifyTrackedCommit(ctx, p, q); err != nil {
			return Pull{}, err
		}
	}
	return c.applyTrackedRef(ctx, p, q, checkpoint)
}

func (c *Client) prepareTrackedCommit(ctx context.Context, p Publication, q *PublicationProof) error {
	// A zero checkpoint is never evidence of a previous push. Only start
	// from an absent task branch, or the original known correction target.
	pr, err := c.trackedPR(ctx, p, *q)
	if err != nil {
		return err
	}
	head, err := c.trackedHead(ctx, p, p.Branch)
	if err != nil {
		return err
	}
	if head != p.ExpectedHead {
		return conflict("unexpected branch without a saved commit")
	}
	if p.ExpectedPR == 0 {
		if pr != nil {
			return conflict("untracked pull request already exists")
		}
	} else {
		if pr == nil || pr.State != "open" || pr.Head.SHA != head {
			return conflict("correction target no longer matches")
		}
		q.PRID = pr.ID
	}
	tree, err := buildPatchedTree(ctx, p, c.trackedAPI)
	if err != nil {
		return err
	}
	if head != "" {
		tip, err := readGitCommit(ctx, p.Repo, head, c.trackedAPI)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(tip.Message, "\n\nForgePilot-Branch: "+p.Branch) {
			return conflict("original commit does not belong to task")
		}
		if tree == tip.Tree.SHA {
			return ErrNoProgress
		}
	}
	base, err := c.trackedHead(ctx, p, p.Base)
	if err != nil {
		return err
	}
	if base != p.BaseSHA {
		return ErrBaseChanged
	}
	msg, parents := trackedCommitData(p)
	var created struct{ SHA string }
	if err = c.trackedAPI(ctx, "POST", "/repos/"+p.Repo+"/git/commits", commitData(p, msg, tree, parents), &created); err != nil {
		return err
	}
	q.HeadSHA, q.TreeSHA = created.SHA, tree
	if err = q.Validate(p); err != nil {
		return err
	}
	if err = c.verifyTrackedCommit(ctx, p, *q); err != nil {
		return err
	}
	// Last safe point to request a rebuild: no checkpoint or task branch
	// mutation exists yet. Afterwards, preserve the intent for reconciliation.
	base, err = c.trackedHead(ctx, p, p.Base)
	if err != nil {
		return err
	}
	if base != p.BaseSHA {
		return ErrBaseChanged
	}
	return nil
}

func (c *Client) trackedWriteBase(ctx context.Context, p Publication, q PublicationProof) error {
	repoID, err := c.trackedRepoID(ctx, p)
	if err != nil {
		return err
	}
	if repoID != q.RepoID {
		return conflict("repository changed before write")
	}
	base, err := c.trackedHead(ctx, p, p.Base)
	if err != nil {
		return err
	}
	// A durable checkpoint may already correspond to a pushed branch.
	// Never signal ErrBaseChanged, which discards the pending journal.
	if base != p.BaseSHA {
		return conflict("base advanced after commit checkpoint")
	}
	return nil
}

func (c *Client) applyTrackedRef(ctx context.Context, p Publication, q PublicationProof, save func(PublicationProof) error) (Pull, error) {
	pr, err := c.trackedPR(ctx, p, q)
	if err != nil {
		return Pull{}, err
	}
	head, err := c.trackedHead(ctx, p, p.Branch)
	if err != nil {
		return Pull{}, err
	}
	if p.ExpectedPR == 0 {
		if pr != nil {
			return Pull{}, conflict("unowned pull request before creation")
		}
	} else {
		if pr == nil {
			return Pull{}, conflict("tracked pull request missing")
		}
		// A maintainer may have merged or closed immediately after the
		// correction was pushed, before its body could be updated.
		if pr.State == "closed" {
			return terminalCorrection(pr, q, head)
		}
		if pr.Head.SHA != head {
			return Pull{}, conflict("branch and pull request are out of sync")
		}
	}
	if head != q.HeadSHA {
		if head != p.ExpectedHead {
			return Pull{}, conflict("branch moved before publication")
		}
		if err = c.trackedWriteBase(ctx, p, q); err != nil {
			return Pull{}, err
		}
		if err = checkPublicationGuard(ctx, BeforeRefWrite); err != nil {
			return Pull{}, err
		}
		root := "/repos/" + p.Repo + "/git/refs"
		if p.ExpectedPR == 0 {
			err = c.trackedAPI(ctx, "POST", root, map[string]string{"ref": "refs/heads/" + p.Branch, "sha": q.HeadSHA}, nil)
		} else {
			err = c.trackedAPI(ctx, "PATCH", root+"/heads/"+p.Branch, map[string]any{"force": false, "sha": q.HeadSHA}, nil)
		}
		if err != nil {
			return Pull{}, err
		}
	}
	// Re-fetch before the separate PR write. The branch could have moved,
	// or a human could have created, closed or retargeted a PR meanwhile.
	pr, err = c.trackedPR(ctx, p, q)
	if err != nil {
		return Pull{}, err
	}
	head, err = c.trackedHead(ctx, p, p.Branch)
	if err != nil {
		return Pull{}, err
	}
	next := q
	path, method := "/repos/"+p.Repo+"/pulls", "POST"
	body := ""
	if p.ExpectedPR == 0 {
		if pr != nil {
			return Pull{}, conflict("unowned draft appeared before creation")
		}
		if err = c.trackedWriteBase(ctx, p, q); err != nil {
			return Pull{}, err
		}
		next.Stage = "create"
	} else {
		if pr == nil || pr.Head.SHA != q.HeadSHA {
			return Pull{}, conflict("updated pull request head unavailable")
		}
		if pr.State == "closed" {
			return terminalCorrection(pr, q, head)
		}
		next.Stage = "patch"
		path, method, body = fmt.Sprintf("%s/%d", path, p.ExpectedPR), "PATCH", pr.Body
	}
	if head != q.HeadSHA {
		return Pull{}, conflict("branch changed before pull request write")
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return Pull{}, errors.New("cannot prepare publication receipt")
	}
	next.Marker = hex.EncodeToString(nonce[:])
	content := trackedBody(p, next, body)
	if !hasReceipt(p, next, content) {
		return Pull{}, conflict("existing body conflicts with publication receipt")
	}
	data := map[string]any{"body": content}
	if next.Stage == "create" {
		data["head"], data["base"], data["title"], data["draft"] = p.Branch, p.Base, p.Title, true
	}
	if err = checkPublicationGuard(ctx, BeforePullCheckpoint); err != nil {
		return Pull{}, err
	}
	if err = checkpointPublication(ctx, p, q, next, save); err != nil {
		return Pull{}, err
	}
	// The checkpoint may have waited on local persistence. Never knowingly
	// overwrite a maintainer's intervening body edit or publish a moved ref.
	if err = c.checkTrackedWrite(ctx, p, next, body); err != nil {
		return Pull{}, err
	}
	if err = checkPublicationGuard(ctx, BeforePullWrite); err != nil {
		return Pull{}, err
	}
	var reply trackedPull
	if err = c.trackedAPI(ctx, method, path, data, &reply); err != nil {
		return Pull{}, err
	}
	if !c.matchesIdentity(p, next, reply) || reply.Head.SHA != next.HeadSHA || !hasReceipt(p, next, reply.Body) ||
		next.Stage == "create" && (reply.State != "open" || reply.Draft == nil || !*reply.Draft) {
		return Pull{}, conflict("unverified pull request write response")
	}
	// Do not infer state from a sparse write response. The independent
	// detail GET below is mandatory even if this reply includes merged.
	if reply.Merged != nil {
		if _, err = reply.outcome(); err != nil {
			return Pull{}, err
		}
	}
	return c.readTrackedResult(ctx, p, next, &reply)
}

func (c *Client) checkTrackedWrite(ctx context.Context, p Publication, q PublicationProof, prior string) error {
	if q.Stage == "create" {
		if err := c.trackedWriteBase(ctx, p, q); err != nil {
			return err
		}
	} else {
		id, err := c.trackedRepoID(ctx, p)
		if err != nil {
			return err
		}
		if id != q.RepoID {
			return conflict("repository changed before pull request write")
		}
	}
	pr, err := c.trackedPR(ctx, p, q)
	if err != nil {
		return err
	}
	if q.Stage == "create" && pr != nil || q.Stage == "patch" && (pr == nil || pr.State != "open" || pr.Head.SHA != q.HeadSHA || pr.Body != prior) {
		return conflict("pull request changed while checkpointing")
	}
	head, err := c.trackedHead(ctx, p, p.Branch)
	if err != nil {
		return err
	}
	if head != q.HeadSHA {
		return conflict("branch changed while checkpointing")
	}
	return ctx.Err()
}

func terminalCorrection(pr *trackedPull, q PublicationProof, head string) (Pull, error) {
	if q.PRID == 0 || q.PRID != pr.ID || pr.Head.SHA != q.HeadSHA || head != "" && head != q.HeadSHA {
		return Pull{}, conflict("closed pull request does not contain the tracked correction")
	}
	return pr.outcome()
}

func receiptComment(q PublicationProof) string { return "<!-- ForgePilot-Receipt " + q.Marker + " -->" }

func trackedBody(p Publication, q PublicationProof, prior string) string {
	p.Body += "\n\n" + receiptComment(q)
	return managedBody(p, prior, q.HeadSHA)
}

func hasReceipt(p Publication, q PublicationProof, body string) bool {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	return strings.Count(body, receiptComment(q)) == 1 && strings.Contains(body, trackedBody(p, q, ""))
}

func (c *Client) readTrackedResult(ctx context.Context, p Publication, q PublicationProof, ack *trackedPull) (Pull, error) {
	pr, err := c.trackedPR(ctx, p, q)
	if err != nil {
		return Pull{}, err
	}
	if pr == nil || pr.Head.SHA != q.HeadSHA || !hasReceipt(p, q, pr.Body) {
		return Pull{}, conflict("cannot verify original pull request receipt")
	}
	if ack != nil && (pr.ID != ack.ID || pr.Number != ack.Number || pr.URL != ack.URL) {
		return Pull{}, conflict("pull request changed after write")
	}
	if err = c.verifyTrackedCommit(ctx, p, q); err != nil {
		return Pull{}, err
	}
	head, err := c.trackedHead(ctx, p, p.Branch)
	if err != nil {
		return Pull{}, err
	}
	if head != q.HeadSHA && !(pr.State == "closed" && head == "") {
		return Pull{}, conflict("published branch changed")
	}
	return pr.outcome()
}
