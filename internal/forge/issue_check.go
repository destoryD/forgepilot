package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"forgepilot/internal/jsoncheck"
)

// ErrIssueChanged means the original issue is no longer an authorized
// source. Transport, rate and protocol failures give no such evidence.
var ErrIssueChanged = errors.New("GitHub Issue changed or is no longer accessible")

// A rejected credential is loss of access, not proof of a rewritten issue.
// Avoid releasing the discovery key on a permission or token failure.
var ErrIssueDenied = fmt.Errorf("permission denied: %w", ErrIssueChanged)

var issueSchema = jsoncheck.New("issue", jsoncheck.Records{
	"issue": {
		"number": "", "state": "", "closed_at": "", "pull_request": "", "title": "", "body": "",
		"labels": "[]label", "url": "", "html_url": "", "repository_url": "", "repository": "repo",
		"message": "", "error": "", "errors": "",
	},
	"label": {"name": ""},
	"repo":  {"full_name": "", "url": "", "html_url": ""},
})

type issueDetail struct {
	Number       int
	Title, State string
	Labels       []struct{ Name string }
	Body, URL    json.RawMessage
	HTML         json.RawMessage `json:"html_url"`
	RepoURL      json.RawMessage `json:"repository_url"`
	Closed       json.RawMessage `json:"closed_at"`
	Pull         json.RawMessage `json:"pull_request"`
	Repository   *struct {
		Name string `json:"full_name"`
		URL  json.RawMessage
		HTML json.RawMessage `json:"html_url"`
	}
	Message, Error, Errors json.RawMessage
}

func (*issueDetail) checkResponse(method string, resp *http.Response) error {
	if method != http.MethodGet || resp.StatusCode != http.StatusOK || len(resp.Header.Values("Content-Range")) != 0 || len(resp.Header.Values("Link")) != 0 {
		return errObservation
	}
	return nil
}

func (d *issueDetail) UnmarshalJSON(raw []byte) error {
	type wire issueDetail
	if !issueSchema.Object(raw, 32) || json.Unmarshal(raw, (*wire)(d)) != nil ||
		d.Message != nil || d.Error != nil || d.Errors != nil {
		return errObservation
	}
	return nil
}

// Never request a returned URL. Compare only canonical GitHub identities.
func matchIssueURL(raw json.RawMessage, expected string) error {
	if raw == nil {
		return nil
	}
	var link string
	if json.Unmarshal(raw, &link) != nil || link == "" {
		return errObservation
	}
	if len(link) != len(expected) || !strings.EqualFold(link, expected) {
		return ErrIssueChanged
	}
	return nil
}

func (d issueDetail) verify(repo, label string, number int) (Issue, error) {
	if d.Number < 1 {
		return Issue{}, errObservation
	}
	if d.Number != number || d.State == "closed" || d.Pull != nil && d.Pull[0] == '{' {
		return Issue{}, ErrIssueChanged
	}
	// The body must be present. A JSON null is GitHub's empty description.
	issue := Issue{Number: number, Title: d.Title}
	if d.State != "open" || d.Closed != nil && string(d.Closed) != "null" || d.Pull != nil ||
		d.Labels == nil || json.Unmarshal(d.Body, &issue.Body) != nil {
		return Issue{}, errObservation
	}
	api, web := "https://api.github.com/repos/"+repo, "https://github.com/"+repo
	suffix := fmt.Sprintf("/issues/%d", number)
	if err := matchIssueURL(d.URL, api+suffix); err != nil {
		return Issue{}, err
	}
	if err := matchIssueURL(d.HTML, web+suffix); err != nil {
		return Issue{}, err
	}
	if err := matchIssueURL(d.RepoURL, api); err != nil {
		return Issue{}, err
	}
	if r := d.Repository; r != nil {
		if !validRepo(r.Name) {
			return Issue{}, errObservation
		}
		if !strings.EqualFold(repo, r.Name) {
			return Issue{}, ErrIssueChanged
		}
		if err := matchIssueURL(r.URL, api); err != nil {
			return Issue{}, err
		}
		if err := matchIssueURL(r.HTML, web); err != nil {
			return Issue{}, err
		}
	}
	matched := false
	for _, l := range d.Labels {
		if strings.TrimSpace(l.Name) == "" {
			return Issue{}, errObservation
		}
		matched = matched || strings.EqualFold(l.Name, label)
	}
	if !matched {
		return Issue{}, ErrIssueChanged
	}
	issue = issueExcerpt(issue)
	if issue.Title == "" {
		return Issue{}, errObservation
	}
	return issue, nil
}

// CheckIssue reads the specific source exactly once. The caller compares the
// returned scan-compatible text with the task admitted from that issue.
func (c *Client) CheckIssue(ctx context.Context, repo, label string, number int) (Issue, error) {
	if !validRepo(repo) || number < 1 || label == "" || strings.TrimSpace(label) != label ||
		len(label) > 256 || strings.ContainsAny(label, ",\r\n\x00") {
		return Issue{}, errors.New("invalid repository, issue number or label")
	}
	var d issueDetail
	err := c.apiWithRetry(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d", repo, number), nil, &d, false)
	if err != nil {
		var status *apiStatusError
		switch {
		case errors.Is(err, ErrRateLimited):
			return Issue{}, err
		case ctx.Err() != nil:
			return Issue{}, ctx.Err()
		case errors.Is(err, unauthorized), errors.As(err, &status) && status.code == http.StatusForbidden:
			return Issue{}, ErrIssueDenied
		case errors.Is(err, notFound), errors.As(err, &status) && status.code == http.StatusGone:
			return Issue{}, ErrIssueChanged
		default:
			return Issue{}, errObservation
		}
	}
	if err := ctx.Err(); err != nil {
		return Issue{}, err
	}
	return d.verify(repo, label, number)
}
