package forge

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type checkRun struct {
	ID           int64
	Head         string `json:"head_sha"`
	Name, Status string
	App          *struct{ ID int64 }
	Conclusion   *string
	Output       struct{ Title, Summary string }
}

type failedCheck struct {
	revision, text string
	diagnostic     bool
}

// Record positions in the sorted failure sets independently of the bounded
// feedback. A diagnostic can appear or disappear after the text cut-off even
// when another check still has output and the overall failure flag is stable.
func (o *observation) addFailure(source string, index int, f failedCheck) {
	if f.diagnostic {
		o.ciDiagnostics += fmt.Sprintf("|%s%d", source, index)
	}
	o.add(f.revision, f.text)
}

// Only completed observations of the requested SHA can trigger repairs.
// A previous failure mixed with a rerun of the same name is ambiguous even
// with filter=latest (multiple suites may use the same display name).
func (c *Client) checkFailures(ctx context.Context, root, sha string) (observation, error) {
	var pages statusPages
	var out observation
	ids := map[int64]bool{}
	// A display name is not globally unique. Distinguish known GitHub
	// Apps, but an unidentified producer cannot disambiguate a rerun.
	names := map[string]map[int64]bool{}
	failures := map[int64]failedCheck{}
	for page := 1; ; page++ {
		var checks struct {
			Total *int       `json:"total_count"`
			Runs  []checkRun `json:"check_runs"`
		}
		path := fmt.Sprintf("%s/check-runs?filter=latest&per_page=100&page=%d", root, page)
		next, err := c.statusGET(ctx, path, &checks)
		if err != nil {
			return observation{}, err
		}
		if checks.Runs == nil {
			return observation{}, errObservation
		}
		more, err := pages.more(len(checks.Runs), checks.Total, next)
		if err != nil {
			return observation{}, err
		}
		for _, run := range checks.Runs {
			name := strings.TrimSpace(run.Name)
			if run.ID <= 0 || ids[run.ID] || name == "" || run.Head != sha {
				return observation{}, errObservation
			}
			ids[run.ID] = true
			failed := false
			switch run.Status {
			case "queued", "in_progress", "waiting", "requested", "pending":
				if run.Conclusion != nil {
					return observation{}, errObservation
				}
			case "completed":
				if run.Conclusion == nil {
					return observation{}, errObservation
				}
				switch *run.Conclusion {
				case "failure", "timed_out", "startup_failure":
					failed = true
				case "success", "neutral", "cancelled", "action_required", "skipped", "stale":
				default:
					return observation{}, errObservation
				}
			default:
				return observation{}, errObservation
			}
			var appID int64
			if run.App != nil {
				appID = run.App.ID
				if appID <= 0 {
					return observation{}, errObservation
				}
			}
			if names[name] == nil {
				names[name] = map[int64]bool{}
			}
			if previous, found := names[name][appID]; found && previous != failed {
				return observation{}, errChanged
			}
			names[name][appID] = failed
			if failed {
				failures[run.ID] = failedCheck{
					revision: fmt.Sprintf("run:%d:%d:%s", appID, run.ID, *run.Conclusion),
					text:     excerpt(run.Name+": "+run.Output.Title+"\n"+run.Output.Summary, 2000),
					diagnostic: *run.Conclusion == "timed_out" || *run.Conclusion == "failure" &&
						(strings.TrimSpace(run.Output.Title) != "" || strings.TrimSpace(run.Output.Summary) != ""),
				}
			}
		}
		if !more {
			break
		}
	}
	for _, apps := range names {
		if unknown, found := apps[0]; found {
			for _, result := range apps {
				if result != unknown {
					return observation{}, errChanged
				}
			}
		}
	}
	// GitHub does not guarantee a stable order among equally recent runs.
	for i, id := range slices.Sorted(maps.Keys(failures)) {
		out.addFailure("run", i, failures[id])
	}
	return out, nil
}

type combinedStatus struct {
	State, SHA string
	Repository trackedRepo
	Total      *int `json:"total_count"`
	Count      *int `json:"status_count"`
	Statuses   []struct {
		ID                          int64
		Context, Description, State string
	}
}

func (c *Client) combinedFailures(ctx context.Context, root, repo, sha string, repoID int64) (observation, error) {
	var out observation
	var pages statusPages
	contexts := map[string]bool{}
	ids := map[int64]bool{}
	failures := map[string]failedCheck{}
	state := ""
	pending := false
	for page := 1; ; page++ {
		var combined combinedStatus
		next, err := c.statusGET(ctx, fmt.Sprintf("%s/status?per_page=100&page=%d", root, page), &combined)
		if err != nil {
			return observation{}, err
		}
		// Individual combined-status entries have no SHA. The outer SHA
		// and repository must be correct on every page, including page 1.
		if combined.SHA != sha || !matchesStatusRepo(combined.Repository, repo) || combined.Repository.ID < 0 ||
			repoID > 0 && combined.Repository.ID > 0 && combined.Repository.ID != repoID ||
			combined.State == "" || state != "" && state != combined.State || combined.Statuses == nil {
			return observation{}, errObservation
		}
		if combined.Repository.ID > 0 {
			repoID = combined.Repository.ID
		}
		state = combined.State
		if combined.Total == nil {
			combined.Total = combined.Count
		} else if combined.Count != nil && *combined.Count != *combined.Total {
			return observation{}, errObservation
		}
		more, err := pages.more(len(combined.Statuses), combined.Total, next)
		if err != nil {
			return observation{}, err
		}
		for _, s := range combined.Statuses {
			key := strings.ToLower(strings.TrimSpace(s.Context))
			if key == "" || contexts[key] || s.ID < 0 || s.ID > 0 && ids[s.ID] {
				return observation{}, errObservation
			}
			if s.ID > 0 {
				ids[s.ID] = true
			}
			contexts[key] = true
			switch s.State {
			case "failure", "error":
				failures[key] = failedCheck{
					revision:   fmt.Sprintf("status:%d:%s", s.ID, s.State),
					text:       excerpt(s.Context+": "+s.Description, 1000),
					diagnostic: strings.TrimSpace(s.Description) != "",
				}
			case "pending":
				pending = true
			case "success":
			default:
				return observation{}, errObservation
			}
		}
		if !more {
			break
		}
	}
	out.repoID = repoID
	if len(failures) > 0 {
		out.add("combined", "Commit checks failed.")
		for i, key := range slices.Sorted(maps.Keys(failures)) {
			out.addFailure("status", i, failures[key])
		}
	}
	// Empty combined results are usually pending; neither pending nor a
	// successful empty result is positive evidence of failure.
	switch state {
	case "failure":
		if out.text == "" {
			return observation{}, errObservation
		}
	case "success", "pending":
		if out.text != "" || len(contexts) > 0 && (state == "pending") != pending {
			return observation{}, errObservation
		}
	default:
		return observation{}, errObservation
	}
	return out, nil
}

func (c *Client) failures(ctx context.Context, repo, sha string, repoID int64) (observation, error) {
	if !validRepo(repo) || !statusSHA(sha) {
		return observation{}, errObservation
	}
	root := "/repos/" + repo + "/commits/" + sha
	out, err := c.checkFailures(ctx, root, sha)
	if err != nil {
		return observation{}, err
	}
	combined, err := c.combinedFailures(ctx, root, repo, sha, repoID)
	if err != nil {
		return observation{}, err
	}
	if combined.text != "" {
		out.add(combined.revision, combined.text)
		out.ciDiagnostics += combined.ciDiagnostics
	}
	// A check run can be the sole failure even if combined has no statuses.
	// Bind both observations to its repository ID whenever supplied.
	if out.text != "" {
		out.repoID = combined.repoID
	}
	return out, nil
}

// BaseFailure describes only a reproducible failure on the current tip.
// The second observation also protects against reruns on the same SHA.
func (c *Client) BaseFailure(ctx context.Context, repo, ref string) (string, string, error) {
	if !ValidTarget(repo, ref) {
		return "", "", errObservation
	}
	read := func() (string, error) { return c.trackedHead(ctx, Publication{Repo: repo}, ref) }
	sha, err := read()
	if err != nil {
		return "", "", err
	}
	failures, err := c.failures(ctx, repo, sha, 0)
	if err != nil {
		return "", "", err
	}
	if failures.text == "" {
		return sha, "", nil
	}
	latest, err := c.failures(ctx, repo, sha, 0)
	if err != nil {
		return "", "", err
	}
	current, err := read()
	if err != nil {
		return "", "", err
	}
	// The PR repair policy does not change which failures are discovered
	// on a base branch. Compare the same identity and text fields as before.
	latest.ciDiagnostics, failures.ciDiagnostics = "", ""
	if current != sha || latest != failures {
		return "", "", errChanged
	}
	return sha, failures.text, nil
}
