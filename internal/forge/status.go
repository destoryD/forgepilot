package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

type Issue struct {
	Number      int
	Title, Body string
}

func issueExcerpt(i Issue) Issue {
	i.Title = strings.Join(strings.Fields(excerpt(i.Title, 256)), " ")
	i.Body = excerpt(i.Body, 6000)
	return i
}

func (c *Client) Issues(ctx context.Context, repo, label string) ([]Issue, error) {
	if !validRepo(repo) || strings.TrimSpace(label) == "" || strings.Contains(label, ",") {
		return nil, errors.New("invalid repository or issue label")
	}
	var out []Issue
	for page := 1; page <= 5; page++ {
		var list []struct {
			Issue
			Pull   *struct{} `json:"pull_request"`
			State  string
			Labels []struct{ Name string }
		}
		path := fmt.Sprintf("/repos/%s/issues?state=open&labels=%s&per_page=100&page=%d", repo, url.QueryEscape(label), page)
		if err := c.api(ctx, "GET", path, nil, &list); err != nil {
			return nil, err
		}
		for _, entry := range list {
			if entry.Pull != nil || entry.State != "open" {
				continue
			}
			for _, l := range entry.Labels {
				if strings.EqualFold(label, l.Name) {
					out = append(out, issueExcerpt(entry.Issue))
					break
				}
			}
		}
		if len(list) < 100 {
			break
		}
	}
	return out, nil
}

type Status struct {
	State, HeadSHA, Feedback  string
	BaseRef, HeadRef, BaseSHA string
	// Multiple feedback types can require manual handling at once.
	Conflict, ChangesRequested, Failed bool
	// CI failed, but no failing signal provided a diagnostic or timeout.
	CIUnexplained bool
	// A null mergeable value means GitHub is still computing conflicts.
	MergeabilityUnknown bool
	RepoID, PRID        int64 // Immutable identities of the observed repository and pull request.
}

// All remote text is untrusted. Limit model context and remove recognized
// credential patterns from issue descriptions, feedback and CI summaries.
func excerpt(s string, limit int) string {
	s = secretValue.ReplaceAllString(s, "[redacted]")
	r := []rune(strings.TrimSpace(s))
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return string(r)
}

// Include immutable signal IDs when comparing observations. A second run
// with the same display name or a new review with the same body is a change.
// Bound untrusted prose independently of the IDs used to detect such races.
type observation struct {
	revision, text string
	full           bool
	repoID         int64
	ciDiagnostics  string
}

func (o *observation) add(revision, text string) {
	o.revision += "|" + revision
	if text == "" || o.full {
		return
	}
	if o.text != "" {
		o.text += "\n"
	}
	o.text += text
	if len(o.text) > 4000 && utf8.RuneCountInString(o.text) > 4000 {
		o.text = excerpt(o.text, 4000)
		o.full = true
	}
}

type observedPR struct {
	trackedPull
	Mergeable *bool
}

func matchesStatusRepo(r trackedRepo, repo string) bool {
	return validRepo(r.Name) && strings.EqualFold(r.Name, repo)
}

func statusSHA(v string) bool {
	return objectID.MatchString(v) && v != "0000000000000000000000000000000000000000"
}

func (c *Client) readStatusPR(ctx context.Context, root, repo string, number int) (observedPR, Status, error) {
	var p observedPR
	links, err := c.statusGET(ctx, root, &p)
	if err != nil {
		return observedPR{}, Status{}, err
	}
	if links != (statusLinks{}) || p.ID <= 0 || p.Number != number || !matchesStatusRepo(p.Base.Repo, repo) || !matchesStatusRepo(p.Head.Repo, repo) ||
		p.Head.Repo.ID <= 0 || p.Base.Repo.ID != p.Head.Repo.ID || !validBranch(p.Head.Ref) || !validBranch(p.Base.Ref) || p.Head.Ref == p.Base.Ref ||
		!statusSHA(p.Base.SHA) {
		return observedPR{}, Status{}, errObservation
	}
	// merge_commit_sha can describe a temporary test merge while open.
	// Only a mutually consistent detail response establishes a terminal PR.
	result, err := p.outcome()
	if err != nil {
		return observedPR{}, Status{}, errObservation
	}
	state := result.Terminal
	if state == "" {
		state = "open"
	}
	return p, Status{State: state, HeadSHA: p.Head.SHA, BaseSHA: p.Base.SHA, BaseRef: p.Base.Ref, HeadRef: p.Head.Ref,
		RepoID: result.RepoID, PRID: result.PRID,
		MergeabilityUnknown: state == "open" && p.Mergeable == nil}, nil
}

type feedback struct{ review, checks observation }

func (c *Client) readFeedback(ctx context.Context, root, repo string, p observedPR, include func(string) bool) (feedback, error) {
	notes, err := c.reviews(ctx, root, p.Head.SHA, include)
	if err != nil {
		return feedback{}, err
	}
	checks, err := c.failures(ctx, repo, p.Head.SHA, p.Head.Repo.ID)
	if err != nil {
		return feedback{}, err
	}
	return feedback{notes, checks}, nil
}

// PullIdentity reads just the verified detail. Binding an old task never
// needs comments, check output, model context or GitHub write access.
func (c *Client) PullIdentity(ctx context.Context, repo string, number int) (Status, error) {
	if !validRepo(repo) || number <= 0 {
		return Status{}, errObservation
	}
	_, s, err := c.readStatusPR(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), repo, number)
	return s, err
}

// Status reports workflow signals, not merge authorization. In particular,
// "open" does not imply CI completion, approval or mergeability.
func (c *Client) Status(ctx context.Context, repo string, number int) (Status, error) {
	return c.StatusForPaths(ctx, repo, number, nil)
}

// StatusForPaths preserves all active feedback types so a higher-priority
// signal cannot bypass a manual policy on another. Verify a prospective
// repair twice, including a final independent pull request detail read.
func (c *Client) StatusForPaths(ctx context.Context, repo string, number int, include func(string) bool) (Status, error) {
	if !validRepo(repo) || number <= 0 {
		return Status{}, errors.New("invalid GitHub PR")
	}
	root := fmt.Sprintf("/repos/%s/pulls/%d", repo, number)
	p, s, err := c.readStatusPR(ctx, root, repo, number)
	if err != nil || s.State != "open" {
		return s, err
	}
	first, err := c.readFeedback(ctx, root, repo, p, include)
	conflict := p.Mergeable != nil && !*p.Mergeable
	if err == nil && !conflict && first == (feedback{}) {
		return s, nil
	}
	var latest feedback
	if err == nil {
		latest, err = c.readFeedback(ctx, root, repo, p, include)
	}
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	// A merge/closure may supersede even an API error on an obsolete SHA.
	current, fresh, readErr := c.readStatusPR(ctx, root, repo, number)
	if readErr != nil {
		return Status{}, readErr
	}
	if p.ID != current.ID || p.Head.Repo.ID != current.Head.Repo.ID {
		return Status{}, errChanged
	}
	if fresh.State != "open" || fresh.HeadSHA != s.HeadSHA || fresh.HeadRef != s.HeadRef || fresh.BaseRef != s.BaseRef {
		return fresh, nil
	}
	if err != nil {
		return Status{}, err
	}
	if latest != first || p.Base.SHA != current.Base.SHA || conflict != (current.Mergeable != nil && !*current.Mergeable) {
		return Status{}, errChanged
	}
	s = fresh
	s.Conflict = conflict
	s.ChangesRequested = first.review.text != ""
	s.Failed = first.checks.text != ""
	s.CIUnexplained = s.Failed && first.checks.ciDiagnostics == ""
	var msg []string
	if s.Conflict {
		msg = append(msg, "Rebuild the change against the latest base branch to resolve the merge conflict.")
	}
	limit := 4000
	if s.ChangesRequested && s.Failed {
		limit = 1900
	}
	if s.ChangesRequested {
		msg = append(msg, excerpt(first.review.text, limit))
	}
	if s.Failed {
		msg = append(msg, excerpt(first.checks.text, limit))
	}
	switch {
	case s.Conflict:
		s.State = "conflict"
	case s.ChangesRequested:
		s.State = "changes_requested"
	case s.Failed:
		s.State = "failed"
	}
	s.Feedback = excerpt(strings.Join(msg, "\n"), 4000)
	return s, nil
}
