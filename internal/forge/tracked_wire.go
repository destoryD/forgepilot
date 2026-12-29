package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"forgepilot/internal/jsoncheck"
)

// GitHub returns metadata we don't use. Ignore unrelated fields, but never
// accept duplicate keys or differently cased aliases of ownership fields.
var trackedSchema = jsoncheck.New("response", jsoncheck.Records{
	"response": {"id": "", "number": "", "type": "", "login": "", "slug": "", "client_id": "", "full_name": "", "html_url": "",
		"error": "", "errors": "", "message": "", "state": "", "body": "", "draft": "", "merged": "", "closed_at": "", "merged_at": "",
		"merge_commit_sha": "", "user": "user", "base": "side", "head": "side", "sha": "", "tree": "git", "parents": "[]git",
		"object": "git", "ref": "", "truncated": ""},
	"user":       {"id": "", "type": "", "login": ""},
	"side":       {"repo": "repository", "ref": "", "sha": ""},
	"repository": {"id": "", "full_name": ""},
	"git":        {"sha": "", "type": "", "path": "", "mode": ""},
})

type trackedResponse struct{ dst any }

func (v *trackedResponse) checkResponse(method string, r *http.Response) error {
	if r.StatusCode != http.StatusOK && !(method == http.MethodPost && r.StatusCode == http.StatusCreated) || r.Header.Get("Content-Range") != "" {
		return conflict("incomplete GitHub response")
	}
	// We request two PRs and accept at most one. If GitHub indicates any
	// pagination we cannot establish uniqueness, even on a short first page.
	if _, list := v.dst.(*[]trackedPull); list && len(r.Header.Values("Link")) != 0 {
		return conflict("incomplete pull request list")
	}
	return nil
}

func (v *trackedResponse) UnmarshalJSON(b []byte) error {
	valid := func(raw []byte) bool {
		var envelope struct{ Error, Errors json.RawMessage }
		return trackedSchema.Object(raw, 32) && json.Unmarshal(raw, &envelope) == nil && envelope.Error == nil && envelope.Errors == nil
	}
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var rows []json.RawMessage
		if json.Unmarshal(b, &rows) != nil || len(rows) > 2 {
			return errors.New("invalid pull list")
		}
		for _, raw := range rows {
			if !valid(raw) {
				return errors.New("invalid pull entry")
			}
		}
	} else if !valid(b) {
		return errors.New("invalid GitHub object")
	}
	return json.Unmarshal(b, v.dst)
}

func (c *Client) trackedAPI(ctx context.Context, method, path string, body, dst any) error {
	if dst != nil {
		dst = &trackedResponse{dst}
	}
	return c.api(ctx, method, path, body, dst)
}

type trackedActor struct {
	ID          int64
	Type, Login string
}

var appSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)

// A Git commit author string is arbitrary. Resolve the authenticated GitHub
// account independently, then match GitHub's numeric PR creator and type.
func (c *Client) trackedAuthor(ctx context.Context) (trackedActor, error) {
	var actor trackedActor
	path, kind, login := "/user", "User", ""
	if c.Token == "" {
		var app struct {
			ID       int64
			ClientID string `json:"client_id"`
			Slug     string
		}
		jwt, err := c.jwt(time.Now())
		if err != nil {
			return actor, err
		}
		if err = c.request(ctx, "GET", "/app", jwt, nil, &trackedResponse{&app}); err != nil {
			return actor, err
		}
		if app.ID <= 0 || c.AppID == "" || c.AppID != strconv.FormatInt(app.ID, 10) && c.AppID != app.ClientID || !appSlug.MatchString(app.Slug) {
			return actor, conflict("GitHub App identity mismatch")
		}
		kind, login = "Bot", app.Slug+"[bot]"
		path = "/users/" + url.PathEscape(login)
	}
	if err := c.trackedAPI(ctx, "GET", path, nil, &actor); err != nil {
		return trackedActor{}, err
	}
	if actor.ID <= 0 || actor.Type != kind || strings.TrimSpace(actor.Login) == "" || login != "" && !strings.EqualFold(login, actor.Login) {
		return trackedActor{}, conflict("GitHub publishing account mismatch")
	}
	return actor, nil
}

type trackedRepo struct {
	ID   int64
	Name string `json:"full_name"`
}

func (c *Client) trackedRepoID(ctx context.Context, p Publication) (int64, error) {
	var repo trackedRepo
	if err := c.trackedAPI(ctx, "GET", "/repos/"+p.Repo, nil, &repo); err != nil {
		return 0, err
	}
	if repo.ID <= 0 || !validRepo(repo.Name) || !strings.EqualFold(repo.Name, p.Repo) ||
		p.ExpectedRepoID != 0 && repo.ID != p.ExpectedRepoID {
		return 0, conflict("repository identity mismatch")
	}
	return repo.ID, nil
}

func (c *Client) trackedHead(ctx context.Context, p Publication, branch string) (string, error) {
	var ref struct {
		Ref    string
		Object struct{ SHA, Type string }
	}
	if err := c.trackedAPI(ctx, "GET", "/repos/"+p.Repo+"/git/ref/heads/"+branch, nil, &ref); err != nil {
		if branch == p.Branch && errors.Is(err, notFound) {
			return "", nil
		}
		return "", err
	}
	if !objectID.MatchString(ref.Object.SHA) || ref.Ref != "refs/heads/"+branch || ref.Object.Type != "commit" {
		return "", conflict("invalid tracked Git reference")
	}
	return ref.Object.SHA, nil
}

type trackedSide struct {
	SHA, Ref string
	Repo     trackedRepo
}
type trackedPull struct {
	ID            int64
	Number        int
	URL           string `json:"html_url"`
	State, Body   string
	Draft, Merged *bool
	ClosedAt      *time.Time `json:"closed_at"`
	MergedAt      *time.Time `json:"merged_at"`
	MergeSHA      string     `json:"merge_commit_sha"`
	User          trackedActor
	Base, Head    trackedSide
}

func (c *Client) trackedLink(p Publication, n int, link string) bool {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		!strings.EqualFold(u.Path, fmt.Sprintf("/%s/pull/%d", p.Repo, n)) {
		return false
	}
	host := "github.com"
	if c.BaseURL != "" {
		base, err := url.Parse(c.BaseURL)
		if err != nil {
			return false
		}
		host = strings.ToLower(base.Host)
	}
	return strings.EqualFold(u.Host, host) || strings.EqualFold(u.Host, strings.TrimPrefix(host, "api."))
}

func (c *Client) matchesIdentity(p Publication, q PublicationProof, pr trackedPull) bool {
	// On the first read before a correction there is no new proof yet.
	// Check the previous publication's identity before creating any Git
	// objects, and keep checking it on subsequent reads and the write reply.
	return pr.ID > 0 && pr.Number > 0 && (p.ExpectedPR == 0 || pr.Number == p.ExpectedPR) && (q.PRID == 0 || pr.ID == q.PRID) &&
		(p.ExpectedPRID == 0 || pr.ID == p.ExpectedPRID && pr.Head.Repo.ID == p.ExpectedRepoID) &&
		c.trackedLink(p, pr.Number, pr.URL) && pr.User.ID == q.AuthorID && pr.User.Type == q.AuthorType &&
		pr.Base.Ref == p.Base && pr.Head.Ref == p.Branch && pr.Head.Repo.ID == q.RepoID && pr.Base.Repo.ID == q.RepoID &&
		validRepo(pr.Head.Repo.Name) && strings.EqualFold(pr.Head.Repo.Name, p.Repo) &&
		validRepo(pr.Base.Repo.Name) && strings.EqualFold(pr.Base.Repo.Name, p.Repo) && objectID.MatchString(pr.Head.SHA)
}

// Lists omit the merged boolean. Require it in the separate detail response
// and reject contradictory closure/merge fields before releasing a goal.
func (pr trackedPull) outcome() (Pull, error) {
	// Recovery can itself complete a goal. Use the same evidence as normal
	// sync, including rejecting the all-zero Git deletion sentinel.
	if !statusSHA(pr.Head.SHA) || pr.MergeSHA != "" && !statusSHA(pr.MergeSHA) ||
		pr.MergedAt != nil && pr.ClosedAt != nil && pr.MergedAt.After(*pr.ClosedAt) {
		return Pull{}, conflict("invalid pull request commit or timestamps")
	}
	if pr.ID <= 0 || pr.Head.Repo.ID <= 0 || pr.Base.Repo.ID != pr.Head.Repo.ID {
		return Pull{}, conflict("invalid pull request identity")
	}
	out := Pull{Number: pr.Number, URL: pr.URL, HeadSHA: pr.Head.SHA, RepoID: pr.Head.Repo.ID, PRID: pr.ID}
	if pr.Merged != nil {
		switch {
		case pr.State == "open" && !*pr.Merged && pr.ClosedAt == nil && pr.MergedAt == nil:
			return out, nil
		case pr.State == "closed" && pr.ClosedAt != nil && !pr.ClosedAt.IsZero():
			if *pr.Merged && pr.MergedAt != nil && !pr.MergedAt.IsZero() && objectID.MatchString(pr.MergeSHA) {
				out.Terminal = "merged"
				return out, nil
			}
			if !*pr.Merged && pr.MergedAt == nil {
				out.Terminal = "closed"
				return out, nil
			}
		}
	}
	return Pull{}, conflict("incomplete or inconsistent pull request state")
}

// Query all states and at most two records. Never pick the newest PR from
// an ambiguous history, trust the list to prove a merge, or follow URLs.
func (c *Client) trackedPR(ctx context.Context, p Publication, q PublicationProof) (*trackedPull, error) {
	owner, _, _ := strings.Cut(p.Repo, "/")
	query := url.Values{"head": {owner + ":" + p.Branch}, "state": {"all"}, "per_page": {"2"}}
	root := "/repos/" + p.Repo + "/pulls"
	var list []trackedPull
	if err := c.trackedAPI(ctx, "GET", root+"?"+query.Encode(), nil, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	row := list[0]
	if len(list) != 1 || !c.matchesIdentity(p, q, row) {
		return nil, conflict("ambiguous or unrelated pull request")
	}
	var detail trackedPull
	if err := c.trackedAPI(ctx, "GET", root+"/"+strconv.Itoa(row.Number), nil, &detail); err != nil {
		return nil, err
	}
	if !c.matchesIdentity(p, q, detail) || row.ID != detail.ID || row.Number != detail.Number || row.Head.SHA != detail.Head.SHA ||
		row.State != detail.State || row.URL != detail.URL || row.Body != detail.Body || row.Merged != nil && (detail.Merged == nil || *row.Merged != *detail.Merged) ||
		row.ClosedAt != nil && (detail.ClosedAt == nil || !row.ClosedAt.Equal(*detail.ClosedAt)) ||
		row.MergedAt != nil && row.MergeSHA != "" && row.MergeSHA != detail.MergeSHA ||
		row.MergedAt != nil && (detail.MergedAt == nil || !row.MergedAt.Equal(*detail.MergedAt)) {
		return nil, conflict("pull request changed between list and detail")
	}
	if _, err := detail.outcome(); err != nil {
		return nil, err
	}
	return &detail, nil
}
