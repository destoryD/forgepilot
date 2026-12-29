package forge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

type Issue struct {
	Number      int
	Title, Body string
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
					entry.Title = strings.Join(strings.Fields(excerpt(entry.Title, 256)), " ")
					entry.Body = excerpt(entry.Body, 6000)
					out = append(out, entry.Issue)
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
	State, HeadSHA, Feedback string
	BaseRef, HeadRef         string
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

type review struct {
	ID          int64
	State, Body string
	Commit      string `json:"commit_id"`
	User        struct{ Login string }
}

func (c *Client) reviews(ctx context.Context, root, sha string, include func(string) bool) (string, error) {
	// GitHub returns reviews in chronological order. Keep the latest verdict
	// per reviewer; ordinary comments must not erase requested changes.
	byUser := map[string]review{}
	for page := 1; page <= 5; page++ {
		var list []review
		if err := c.api(ctx, "GET", fmt.Sprintf("%s/reviews?per_page=100&page=%d", root, page), nil, &list); err != nil {
			return "", err
		}
		for _, rv := range list {
			if rv.Commit != sha {
				continue
			}
			switch rv.State {
			case "CHANGES_REQUESTED":
				byUser[strings.ToLower(rv.User.Login)] = rv
			case "APPROVED", "DISMISSED":
				delete(byUser, strings.ToLower(rv.User.Login))
			}
		}
		if len(list) < 100 {
			break
		}
		if page == 5 {
			return "", errors.New("too many reviews; manual inspection required")
		}
	}
	if len(byUser) == 0 {
		return "", nil
	}
	ids := map[int64]bool{}
	msg := []string{"Reviewer requested changes."}
	for _, login := range slices.Sorted(maps.Keys(byUser)) {
		v := byUser[login]
		ids[v.ID] = true
		if v.Body != "" {
			msg = append(msg, excerpt(v.Body, 2000))
		}
	}
	var comments []struct {
		Body, Path string
		Commit     string `json:"commit_id"`
		ReviewID   int64  `json:"pull_request_review_id"`
	}
	if err := c.api(ctx, "GET", root+"/comments?per_page=100&sort=created&direction=desc", nil, &comments); err != nil {
		return "", err
	}
	for _, line := range comments {
		if line.Commit == sha && ids[line.ReviewID] && (include == nil || include(line.Path)) {
			msg = append(msg, excerpt(line.Path+": "+line.Body, 1500))
		}
	}
	return excerpt(strings.Join(msg, "\n"), 4000), nil
}

// BaseFailure describes failing checks only for the branch tip observed now.
func (c *Client) BaseFailure(ctx context.Context, repo, ref string) (string, string, error) {
	sha, err := c.resolve(ctx, repo, ref)
	if err != nil {
		return "", "", err
	}
	info, err := c.failures(ctx, "/repos/"+repo+"/commits/"+sha)
	return sha, info, err
}

func (c *Client) failures(ctx context.Context, root string) (string, error) {
	var msg []string
	for page := 1; page <= 5; page++ {
		var checks struct {
			Total int `json:"total_count"`
			Runs  []struct {
				Name, Conclusion string
				Output           struct{ Title, Summary string }
			} `json:"check_runs"`
		}
		path := fmt.Sprintf("%s/check-runs?filter=latest&per_page=100&page=%d", root, page)
		if err := c.api(ctx, "GET", path, nil, &checks); err != nil {
			return "", err
		}
		for _, run := range checks.Runs {
			switch run.Conclusion {
			case "failure", "timed_out", "startup_failure":
				msg = append(msg, excerpt(run.Name+": "+run.Output.Title+"\n"+run.Output.Summary, 2000))
			}
		}
		if len(checks.Runs) < 100 || (checks.Total > 0 && checks.Total <= page*100) {
			break
		}
		if page == 5 {
			return "", errors.New("too many check runs; manual inspection required")
		}
	}
	var combined struct {
		State    string
		Statuses []struct{ Context, Description, State string }
	}
	if err := c.api(ctx, "GET", root+"/status?per_page=100", nil, &combined); err != nil {
		return "", err
	}
	if combined.State == "failure" {
		msg = append(msg, "Commit checks failed.")
		for _, s := range combined.Statuses {
			if s.State == "failure" || s.State == "error" {
				msg = append(msg, excerpt(s.Context+": "+s.Description, 1000))
			}
		}
	}
	return excerpt(strings.Join(msg, "\n"), 4000), nil
}

// Status reports workflow signals, not merge authorization. In particular,
// "open" does not imply CI completion, approval or mergeability.
func (c *Client) Status(ctx context.Context, repo string, number int) (Status, error) {
	return c.StatusForPaths(ctx, repo, number, nil)
}

// StatusForPaths filters inline review comments before joining them with
// free-form feedback. A denied comment must not erase a reviewer's veto.
func (c *Client) StatusForPaths(ctx context.Context, repo string, number int, include func(string) bool) (Status, error) {
	if !validRepo(repo) || number <= 0 {
		return Status{}, errors.New("invalid GitHub PR")
	}
	root := fmt.Sprintf("/repos/%s/pulls/%d", repo, number)
	var p pullResult
	if err := c.api(ctx, "GET", root, nil, &p); err != nil {
		return Status{}, err
	}
	if p.Number != number || !strings.EqualFold(p.Base.Repo.FullName, repo) || !strings.EqualFold(p.Head.Repo.FullName, repo) ||
		p.Base.Ref == "" || p.Head.Ref == "" || !objectID.MatchString(p.Head.SHA) || p.Merged && p.State != "closed" {
		return Status{}, errors.New("mismatched GitHub pull request")
	}
	s := Status{HeadSHA: p.Head.SHA, State: "open", BaseRef: p.Base.Ref, HeadRef: p.Head.Ref}
	switch {
	case p.Merged:
		s.State = "merged"
	case p.State == "closed":
		s.State = "closed"
	case p.State != "open" || !objectID.MatchString(s.HeadSHA):
		return Status{}, errors.New("invalid PR state")
	case p.Mergeable != nil && !*p.Mergeable:
		s.State = "conflict"
		s.Feedback = "Rebuild the change against the latest base branch to resolve the merge conflict."
	default:
		notes, err := c.reviews(ctx, root, s.HeadSHA, include)
		if err != nil {
			return Status{}, err
		}
		if notes != "" {
			s.State = "changes_requested"
			s.Feedback = notes
			return s, nil
		}
		failures, err := c.failures(ctx, "/repos/"+repo+"/commits/"+s.HeadSHA)
		if err != nil {
			return Status{}, err
		}
		if failures != "" {
			s.State = "failed"
			s.Feedback = failures
		}
	}
	return s, nil
}
