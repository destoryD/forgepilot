package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"forgepilot/internal/jsoncheck"
)

var (
	errObservation = errors.New("incomplete or inconsistent GitHub observation")
	errChanged     = errors.New("GitHub state changed while reading feedback; synchronize again")
)

// GitHub can add unrelated metadata. Ownership and decision fields must have
// exactly the documented spelling, including in nested check runs and users.
var statusSchema = jsoncheck.New("response", jsoncheck.Records{
	"response": {
		"id": "", "number": "", "state": "", "mergeable": "", "merged": "", "merged_at": "", "closed_at": "", "merge_commit_sha": "",
		"base": "side", "head": "side", "user": "user", "body": "", "path": "", "pull_request_review_id": "", "commit_id": "",
		"submitted_at": "", "sha": "", "repository": "repo", "statuses": "[]status", "check_runs": "[]check",
		"total_count": "", "status_count": "", "error": "", "errors": "",
	},
	"side":   {"ref": "", "sha": "", "repo": "repo"},
	"repo":   {"id": "", "full_name": ""},
	"user":   {"id": "", "login": ""},
	"check":  {"id": "", "head_sha": "", "name": "", "status": "", "conclusion": "", "output": "output", "app": "user"},
	"output": {"title": "", "summary": ""},
	"status": {"id": "", "state": "", "context": "", "description": ""},
})

type statusResponse struct {
	dst   any
	links statusLinks
}

type statusLinks struct {
	first, prev, next, last int
}

var linkRelation = regexp.MustCompile(`(?i)^\s*<([^>]+)>\s*;\s*rel\s*=\s*("[a-z]+"|[a-z]+)\s*$`)

func (r *statusResponse) checkResponse(method string, resp *http.Response) error {
	if method != http.MethodGet || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" {
		return errObservation
	}
	// Never follow the upstream URL. Generate the next numbered request
	// ourselves and reject unexplained pagination on a short page.
	for _, line := range resp.Header.Values("Link") {
		for _, part := range strings.Split(line, ",") {
			relation := linkRelation.FindStringSubmatch(part)
			if len(relation) != 3 {
				return errObservation
			}
			// These endpoints use numbered pages. Check only the page
			// number, never issue a request to the URL in the header.
			u, err := url.Parse(relation[1])
			if err != nil {
				return errObservation
			}
			values, err := url.ParseQuery(u.RawQuery)
			if err != nil || len(values["page"]) != 1 {
				return errObservation
			}
			page, err := strconv.Atoi(values.Get("page"))
			if err != nil || page < 1 {
				return errObservation
			}
			var dest *int
			switch strings.ToLower(strings.Trim(relation[2], "\"")) {
			case "next":
				dest = &r.links.next
			case "first":
				dest = &r.links.first
			case "prev":
				dest = &r.links.prev
			case "last":
				dest = &r.links.last
			default:
				return errObservation
			}
			if *dest != 0 {
				return errObservation
			}
			*dest = page
		}
	}
	return nil
}

func (r *statusResponse) UnmarshalJSON(raw []byte) error {
	valid := func(row []byte) bool {
		var envelope struct{ Error, Errors json.RawMessage }
		return statusSchema.Object(row, 32) && json.Unmarshal(row, &envelope) == nil && envelope.Error == nil && envelope.Errors == nil
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		var rows []json.RawMessage
		if json.Unmarshal(raw, &rows) != nil || len(rows) > 100 {
			return errObservation
		}
		for _, row := range rows {
			if !valid(row) {
				return errObservation
			}
		}
	} else if !valid(raw) {
		return errObservation
	}
	return json.Unmarshal(raw, r.dst)
}

func (c *Client) statusGET(ctx context.Context, path string, dst any) (statusLinks, error) {
	response := &statusResponse{dst: dst}
	err := c.api(ctx, http.MethodGet, path, nil, response)
	return response.links, err
}

// Respect the existing five-page cap. Reviews/comments have no count. For
// check runs and combined statuses, verify a total when GitHub supplies it.
type statusPages struct {
	total *int
	seen  int
}

func (p *statusPages) more(n int, total *int, links statusLinks) (bool, error) {
	page := p.seen/100 + 1
	next := links.next != 0
	if n > 100 || next && (n != 100 || links.next != page+1) ||
		links.prev != 0 && links.prev != page-1 || links.first != 0 && links.first != 1 ||
		links.last != 0 && (links.last < page || next && links.last < links.next || !next && links.last > page) {
		return false, errObservation
	}
	// A filled last page need not have a total (reviews and comments).
	// Only an explicit backward link proves the page is part of an ended
	// series. With no Link information keep the existing conservative cap.
	last := links.prev != 0 && !next
	if p.seen > 0 && ((p.total == nil) != (total == nil) || total != nil && *total != *p.total) {
		return false, errChanged
	}
	p.total = total
	p.seen += n
	more := n == 100 && !last
	if total != nil {
		if *total < p.seen || *total > p.seen && !more || *total == p.seen && next {
			return false, errObservation
		}
		more = *total > p.seen
	}
	if more && p.seen >= 500 {
		return false, errors.New("too many GitHub signals; manual inspection required")
	}
	return more, nil
}
