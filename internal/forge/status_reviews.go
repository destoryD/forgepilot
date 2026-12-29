package forge

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"
)

type review struct {
	ID          int64
	State, Body string
	Commit      string `json:"commit_id"`
	User        struct{ ID int64 }
	Submitted   *time.Time `json:"submitted_at"`
}

type reviewLine struct {
	ID         int64
	Body, Path string
	Commit     string `json:"commit_id"`
	ReviewID   int64  `json:"pull_request_review_id"`
	User       struct{ ID int64 }
}

func (c *Client) reviews(ctx context.Context, root, sha string, include func(string) bool) (observation, error) {
	// Reviews are chronological. Distinguish stable numeric identities, not
	// editable login names. An ordinary comment never clears an active veto.
	byUser := map[int64]review{}
	seen := map[int64]bool{}
	var pages statusPages
	var previous time.Time
	for page := 1; ; page++ {
		var rows []review
		next, err := c.statusGET(ctx, fmt.Sprintf("%s/reviews?per_page=100&page=%d", root, page), &rows)
		if err != nil {
			return observation{}, err
		}
		more, err := pages.more(len(rows), nil, next)
		if err != nil {
			return observation{}, err
		}
		for _, v := range rows {
			if v.ID <= 0 || seen[v.ID] {
				return observation{}, errObservation
			}
			seen[v.ID] = true
			switch v.State {
			case "PENDING", "COMMENTED":
				continue
			case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			default:
				return observation{}, errObservation
			}
			if !statusSHA(v.Commit) {
				return observation{}, errObservation
			}
			if v.Commit != sha {
				continue
			}
			if v.User.ID <= 0 {
				return observation{}, errObservation
			}
			if v.Submitted != nil {
				if v.Submitted.IsZero() || v.Submitted.Before(previous) {
					return observation{}, errChanged
				}
				previous = *v.Submitted
			}
			if v.State == "CHANGES_REQUESTED" {
				byUser[v.User.ID] = v
			} else {
				delete(byUser, v.User.ID)
			}
		}
		if !more {
			break
		}
	}
	if len(byUser) == 0 {
		return observation{}, nil
	}
	var out observation
	out.add("review", "Reviewer requested changes.")
	ids := map[int64]int64{}
	for _, user := range slices.Sorted(maps.Keys(byUser)) {
		v := byUser[user]
		ids[v.ID] = user
		out.add(fmt.Sprintf("%d:%d", user, v.ID), excerpt(v.Body, 2000))
	}
	pages = statusPages{}
	seen = map[int64]bool{}
	for page := 1; ; page++ {
		var lines []reviewLine
		next, err := c.statusGET(ctx, fmt.Sprintf("%s/comments?per_page=100&sort=created&direction=desc&page=%d", root, page), &lines)
		if err != nil {
			return observation{}, err
		}
		more, err := pages.more(len(lines), nil, next)
		if err != nil {
			return observation{}, err
		}
		for _, line := range lines {
			if line.ID <= 0 || seen[line.ID] || !statusSHA(line.Commit) {
				return observation{}, errObservation
			}
			seen[line.ID] = true
			user, current := ids[line.ReviewID]
			if !current || line.Commit != sha {
				continue
			}
			if line.User.ID <= 0 || line.Path == "" {
				return observation{}, errObservation
			}
			// A reply from someone else is not the reviewer's instruction.
			if line.User.ID != user || !safePath(line.Path) || include != nil && !include(line.Path) {
				continue
			}
			out.add(fmt.Sprintf("line:%d", line.ID), excerpt(line.Path+": "+line.Body, 1500))
		}
		if !more {
			break
		}
	}
	return out, nil
}
