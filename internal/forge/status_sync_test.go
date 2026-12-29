package forge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type signalRow = map[string]any

// Transport-only fixture. before can update GitHub's simulated state between
// independent observations, including without a change to the head commit.
type signalServer struct {
	pr, run, checks, combined, review, line signalRow
	reviews, comments                       []signalRow
	branch                                  string
	calls                                   map[string]int
	before                                  func(string, int)
	response                                func(string, http.ResponseWriter) bool
}

const observedAt = "2026-06-03T10:09:27Z"

var otherSHA = strings.Repeat("b", 40)

func statusServer() *signalServer {
	repo := func() signalRow { return signalRow{"id": 4, "full_name": "a/b"} }
	s := &signalServer{
		pr: signalRow{"id": 78, "number": 8, "state": "open", "merged": false, "mergeable": true, "merged_at": nil, "closed_at": nil, "merge_commit_sha": otherSHA,
			"base": signalRow{"ref": "main", "sha": otherSHA, "repo": repo()}, "head": signalRow{"ref": "forgepilot/work", "sha": baseSHA, "repo": repo()}},
		run:      signalRow{"id": 81, "name": "unit", "head_sha": baseSHA, "status": "completed", "conclusion": "success", "output": signalRow{"title": "linux-amd64", "summary": "check output"}},
		review:   signalRow{"id": 21, "user": signalRow{"id": 17, "login": "alice"}, "state": "CHANGES_REQUESTED", "commit_id": baseSHA, "body": "Please fix", "submitted_at": observedAt},
		line:     signalRow{"id": 72, "user": signalRow{"id": 17}, "pull_request_review_id": 21, "path": "src/a.go", "commit_id": baseSHA, "body": "inline request"},
		combined: signalRow{"sha": baseSHA, "repository": repo(), "state": "pending", "total_count": 0, "statuses": []signalRow{}},
		reviews:  []signalRow{}, comments: []signalRow{}, branch: baseSHA, calls: map[string]int{},
	}
	s.checks = signalRow{"total_count": 1, "check_runs": []signalRow{s.run}}
	return s
}

func (s *signalServer) close(merge bool) {
	s.pr["state"], s.pr["closed_at"], s.pr["merged"] = "closed", observedAt, merge
	if merge {
		s.pr["merged_at"] = observedAt
	}
}

func (s *signalServer) client(t *testing.T) *Client {
	t.Helper()
	return fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatalf("unexpected write %s", r.Method)
		}
		op := map[string]string{
			"/repos/a/b/pulls/8": "pr", "/repos/a/b/pulls/8/reviews": "reviews", "/repos/a/b/pulls/8/comments": "comments",
			"/repos/a/b/commits/" + baseSHA + "/check-runs": "checks", "/repos/a/b/commits/" + baseSHA + "/status": "status",
			"/repos/a/b/git/ref/heads/main": "ref",
		}[r.URL.Path]
		if op == "" {
			t.Fatal("unexpected endpoint", r.URL.Path)
		}
		if op == "checks" && r.URL.Query().Get("filter") != "latest" {
			t.Fatal("must select latest checks")
		}
		s.calls[op]++
		if s.before != nil {
			s.before(op, s.calls[op])
		}
		if s.response != nil && s.response(op, w) {
			return
		}
		out := map[string]any{
			"pr": s.pr, "reviews": s.reviews, "comments": s.comments, "checks": s.checks, "status": s.combined,
			"ref": signalRow{"ref": "refs/heads/main", "object": signalRow{"type": "commit", "sha": s.branch}},
		}[op]
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Fatal(err)
		}
	})
}

func (s *signalServer) noSignal(t *testing.T) {
	t.Helper()
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err == nil || got != (Status{}) || strings.Contains(err.Error(), "private-note") {
		t.Fatalf("accepted or exposed invalid observation %+v, %v", got, err)
	}
}

func TestStatusTerminalEvidence(t *testing.T) {
	for _, mode := range []string{"merged-absent", "merged-null", "closed-no-time", "closed-merge-time", "merge-no-time", "merged-no-sha", "merged-short-sha", "merged-zero-sha", "closed-before-merge", "open-merged", "open-closed-at", "other-repo", "id-mismatch", "missing-ref", "missing-sha", "wrong-number", "missing-id", "malformed-time", "alias", "duplicate", "mixed", "partial"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			s.close(true)
			p := s.pr
			switch mode {
			case "merged-absent":
				delete(p, "merged")
			case "merged-null":
				p["merged"] = nil
			case "closed-no-time":
				p["closed_at"] = nil
			case "closed-merge-time":
				p["merged"] = false
			case "merge-no-time":
				p["merged_at"] = nil
			case "merged-no-sha":
				delete(p, "merge_commit_sha")
			case "merged-short-sha":
				p["merge_commit_sha"] = "short"
			case "merged-zero-sha":
				p["merge_commit_sha"] = strings.Repeat("0", 40)
			case "closed-before-merge":
				p["closed_at"] = "2026-01-01T00:00:00Z"
			case "open-merged":
				p["state"] = "open"
			case "open-closed-at":
				p["state"], p["merged"], p["merged_at"] = "open", false, nil
			case "other-repo":
				p["base"].(signalRow)["repo"].(signalRow)["full_name"] = "other/b"
			case "id-mismatch":
				p["head"].(signalRow)["repo"].(signalRow)["id"] = 92
			case "missing-ref":
				delete(p["head"].(signalRow), "ref")
			case "missing-sha":
				delete(p["base"].(signalRow), "sha")
			case "wrong-number":
				p["number"] = 9
			case "missing-id":
				delete(p, "id")
			case "malformed-time":
				p["closed_at"] = "private-note"
			case "alias":
				p["Merged"] = true
			case "mixed":
				p["errors"] = []string{"private-note"}
			case "duplicate":
				s.response = func(op string, w http.ResponseWriter) bool {
					raw, _ := json.Marshal(p)
					fmt.Fprintf(w, `{"merged":false,%s`, raw[1:])
					return true
				}
			case "partial":
				s.response = func(_ string, w http.ResponseWriter) bool { w.WriteHeader(206); return false }
			}
			s.noSignal(t)
			if len(s.calls) != 1 || s.calls["pr"] != 1 {
				t.Fatal("used invalid PR to query feedback", s.calls)
			}
		})
	}
	for _, want := range []string{"open", "closed", "merged"} {
		t.Run(want, func(t *testing.T) {
			s := statusServer()
			s.pr["mergeable"] = nil
			if want != "open" {
				s.close(want == "merged")
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if err != nil || got.State != want || got.HeadSHA != baseSHA || got.BaseSHA != otherSHA || got.Feedback != "" || got.MergeabilityUnknown != (want == "open") || want != "open" && len(s.calls) != 1 {
				t.Fatal(got, s.calls, err)
			}
		})
	}
}

func TestStatusFeedbackSignals(t *testing.T) {
	s := statusServer()
	s.pr["mergeable"] = false
	s.reviews = []signalRow{s.review,
		{"id": 22, "user": signalRow{"id": 18, "login": "alice"}, "state": "APPROVED", "commit_id": baseSHA},
		{"id": 23, "user": signalRow{"id": 17}, "state": "APPROVED", "commit_id": otherSHA},
		{"id": 24, "user": signalRow{"id": 17}, "state": "COMMENTED", "commit_id": baseSHA},
	}
	s.comments = []signalRow{s.line,
		{"id": 73, "user": signalRow{"id": 18}, "pull_request_review_id": 21, "commit_id": baseSHA, "path": "src/a.go", "body": "unrelated reply"},
		{"id": 74, "user": signalRow{"id": 17}, "pull_request_review_id": 21, "commit_id": otherSHA, "path": "src/a.go", "body": "old sha"},
		{"id": 75, "user": signalRow{"id": 17}, "pull_request_review_id": 21, "commit_id": baseSHA, "path": "src/hidden.go", "body": "private-note"},
	}
	s.run["conclusion"] = "failure"
	s.combined = signalRow{"sha": baseSHA, "repository": signalRow{"full_name": "a/b"}, "state": "failure", "statuses": []signalRow{{"state": "error", "context": "lint", "description": "bad ghp_" + strings.Repeat("x", 36)}}}
	got, err := s.client(t).StatusForPaths(t.Context(), "a/b", 8, func(path string) bool { return path == "src/a.go" })
	if err != nil || got.State != "conflict" || got.BaseSHA != otherSHA || !got.Conflict || !got.ChangesRequested || !got.Failed {
		t.Fatal(got, err)
	}
	for _, key := range []string{"Please fix", "inline request", "check output", "lint", "[redacted]"} {
		if !strings.Contains(got.Feedback, key) {
			t.Fatal("omitted", key, got)
		}
	}
	for _, text := range []string{"unrelated reply", "old sha", "hidden.go", "private-note", "ghp_"} {
		if strings.Contains(got.Feedback, text) {
			t.Fatal("included unauthorized feedback")
		}
	}
	for _, op := range []string{"pr", "reviews", "comments", "checks", "status"} {
		if s.calls[op] != 2 {
			t.Fatal("no revalidation", s.calls)
		}
	}
}

func TestStatusRejectsUnverifiedReviews(t *testing.T) {
	for _, mode := range []string{"missing-id", "missing-user", "null-user", "login-only", "no-commit", "bad-commit", "unknown-state", "older", "duplicate", "bad-comment-id", "no-comment-user", "wrong-path", "alias", "truncated", "null-list"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			s.reviews = []signalRow{s.review}
			s.comments = []signalRow{s.line}
			switch mode {
			case "missing-id":
				delete(s.review, "id")
			case "missing-user":
				delete(s.review, "user")
			case "null-user":
				s.review["user"] = nil
			case "login-only":
				s.review["user"] = signalRow{"login": "alice"}
			case "no-commit":
				delete(s.review, "commit_id")
			case "bad-commit":
				s.review["commit_id"] = "bad"
			case "unknown-state":
				s.review["state"] = "unknown"
			case "older":
				s.reviews = append(s.reviews, signalRow{"id": 22, "user": signalRow{"id": 17}, "state": "APPROVED", "commit_id": baseSHA, "submitted_at": "2026-01-01T00:00:00Z"})
			case "duplicate":
				s.reviews = append(s.reviews, s.review)
			case "bad-comment-id":
				delete(s.line, "id")
			case "no-comment-user":
				delete(s.line, "user")
			case "wrong-path":
				s.line["path"] = ""
			case "alias":
				s.review["user"].(signalRow)["ID"] = 17
			case "truncated":
				s.response = func(op string, w http.ResponseWriter) bool {
					if op == "reviews" {
						w.Header().Set("Link", `<https://example.invalid/page2>; rel="next"`)
					}
					return false
				}
			case "null-list":
				s.reviews = nil
			}
			s.noSignal(t)
		})
	}
	for _, final := range []string{"APPROVED", "DISMISSED"} {
		s := statusServer()
		s.reviews = []signalRow{s.review, {"id": 22, "user": signalRow{"id": 17, "login": "new-name"}, "state": final, "commit_id": baseSHA}}
		got, err := s.client(t).Status(t.Context(), "a/b", 8)
		if err != nil || got.State != "open" || got.ChangesRequested || s.calls["comments"] > 0 {
			t.Fatal("stale veto after user rename", got, err)
		}
	}
}

func TestStatusRejectsUnverifiedCI(t *testing.T) {
	for _, mode := range []string{
		"run-no-id", "run-no-name", "run-no-sha", "run-other-sha", "run-no-state", "run-pending-result", "run-no-result", "run-unknown-result",
		"run-unknown-state", "run-duplicate", "run-rerun", "run-incomplete", "run-null", "run-alias", "combined-no-sha", "combined-wrong-sha", "combined-repo",
		"combined-no-repo", "combined-repo-id", "combined-null", "combined-no-context", "combined-false-failure", "combined-false-success",
		"combined-repeated", "combined-incomplete", "combined-empty-failure", "combined-unknown", "combined-mixed", "combined-alias",
	} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			r := s.run
			r["conclusion"] = "failure"
			st := signalRow{"context": "lint", "state": "error", "description": "private-note"}
			c := s.combined
			c["state"], c["statuses"], c["total_count"] = "failure", []signalRow{st}, 1
			switch mode {
			case "run-no-id":
				delete(r, "id")
			case "run-no-name":
				delete(r, "name")
			case "run-no-sha":
				delete(r, "head_sha")
			case "run-other-sha":
				r["head_sha"] = otherSHA
			case "run-no-state":
				delete(r, "status")
			case "run-pending-result":
				r["status"] = "in_progress"
			case "run-no-result":
				r["conclusion"] = nil
			case "run-unknown-result":
				r["conclusion"] = "unrecognized"
			case "run-unknown-state":
				r["status"] = "error"
			case "run-duplicate":
				s.checks["check_runs"], s.checks["total_count"] = []signalRow{r, r}, 2
			case "run-rerun":
				s.checks["check_runs"], s.checks["total_count"] = []signalRow{r, {"id": 82, "head_sha": baseSHA, "name": "unit", "status": "in_progress", "conclusion": nil}}, 2
			case "run-incomplete":
				s.checks["total_count"] = 2
			case "run-null":
				s.checks["check_runs"] = nil
			case "run-alias":
				r["HEAD_SHA"] = baseSHA
			case "combined-no-sha":
				delete(c, "sha")
			case "combined-wrong-sha":
				c["sha"] = otherSHA
			case "combined-repo":
				c["repository"].(signalRow)["full_name"] = "other/b"
			case "combined-no-repo":
				delete(c, "repository")
			case "combined-repo-id":
				c["repository"].(signalRow)["id"] = 5
			case "combined-null":
				c["statuses"] = nil
			case "combined-no-context":
				delete(st, "context")
			case "combined-false-failure":
				st["state"] = "success"
			case "combined-false-success":
				c["state"] = "success"
			case "combined-repeated":
				c["statuses"], c["total_count"] = []signalRow{st, {"state": "success", "context": "Lint"}}, 2
			case "combined-incomplete":
				c["total_count"] = 2
			case "combined-empty-failure":
				c["statuses"], c["total_count"] = []signalRow{}, 0
			case "combined-unknown":
				st["state"] = "bad"
			case "combined-mixed":
				c["error"] = "private-note"
			case "combined-alias":
				st["STATE"] = "error"
			}
			s.noSignal(t)
		})
	}
}

func TestStatusZeroAndOptionalCounts(t *testing.T) {
	for _, mode := range []string{"queued", "waiting", "pending", "requested", "in_progress", "empty", "success", "missing-count", "failure", "timed_out", "startup_failure", "cancelled", "skipped", "neutral", "stale", "action_required"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			want := "open"
			delete(s.combined, "total_count")
			s.combined["status_count"] = 0
			switch mode {
			case "queued", "waiting", "pending", "requested", "in_progress":
				s.run["status"], s.run["conclusion"] = mode, nil
			case "empty":
				s.checks["check_runs"], s.checks["total_count"] = []signalRow{}, 0
			case "missing-count":
				delete(s.combined, "status_count")
				delete(s.checks, "total_count")
				s.combined["state"] = "success"
			default:
				s.run["conclusion"] = mode
				if mode == "failure" || mode == "timed_out" || mode == "startup_failure" {
					want = "failed"
				}
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if err != nil || got.State != want || got.Failed != (want == "failed") {
				t.Fatal(got, err)
			}
		})
	}
}

func TestStatusRechecksBeforeRepair(t *testing.T) {
	for _, mode := range []string{"merged", "closed", "api-error-then-merge", "pushed", "base-moved", "replaced-pr", "renamed", "rerun", "new-run-id", "approved", "no-longer-conflicting", "new-review", "new-ci"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			s.run["conclusion"] = "failure"
			if mode == "approved" || mode == "pushed" {
				s.reviews = []signalRow{s.review}
				s.run["conclusion"] = "success"
			}
			if mode == "no-longer-conflicting" {
				s.pr["mergeable"] = false
				s.run["conclusion"] = "success"
			}
			if mode == "new-ci" {
				s.run["conclusion"] = "success"
				s.pr["mergeable"] = false
			}
			s.before = func(op string, n int) {
				if op == "checks" && n == 1 {
					switch mode {
					case "merged", "api-error-then-merge":
						s.close(true)
					case "closed":
						s.close(false)
					case "base-moved":
						s.pr["base"].(signalRow)["sha"] = strings.Repeat("d", 40)
					case "replaced-pr":
						s.pr["id"] = 888
					case "renamed":
						s.pr["base"].(signalRow)["ref"] = "other"
					case "no-longer-conflicting":
						s.pr["mergeable"] = true
					}
				}
				if op == "reviews" && n == 1 && mode == "pushed" {
					s.pr["head"].(signalRow)["sha"] = otherSHA
				}
				if n == 2 {
					if op == "reviews" && mode == "approved" {
						s.review["state"] = "APPROVED"
					}
					if op == "reviews" && mode == "new-review" {
						s.reviews = []signalRow{s.review}
					}
					if op == "checks" {
						switch mode {
						case "rerun":
							s.run["status"], s.run["conclusion"] = "queued", nil
						case "new-run-id":
							s.run["id"] = 999
						case "new-ci":
							s.run["conclusion"] = "failure"
						}
					}
				}
			}
			if mode == "api-error-then-merge" {
				s.response = func(op string, w http.ResponseWriter) bool {
					if op == "checks" {
						w.WriteHeader(503)
						return true
					}
					return false
				}
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if s.calls["pr"] != 2 || got.Feedback != "" || got.Conflict || got.ChangesRequested || got.Failed {
				t.Fatal("stale feedback survived revalidation", got, err, s.calls)
			}
			switch mode {
			case "merged", "api-error-then-merge":
				if err != nil || got.State != "merged" {
					t.Fatal(got, err)
				}
			case "closed":
				if err != nil || got.State != "closed" {
					t.Fatal(got, err)
				}
			case "pushed":
				if err != nil || got.State != "open" || got.HeadSHA != otherSHA {
					t.Fatal(got, err)
				}
			case "renamed":
				if err != nil || got.State != "open" || got.BaseRef != "other" {
					t.Fatal(got, err)
				}
			default:
				if err == nil || got != (Status{}) {
					t.Fatal("inconsistent evidence triggered repair", got, err)
				}
			}
		})
	}
}

func TestBaseFailureRevalidatesBranchAndChecks(t *testing.T) {
	for _, mode := range []string{"new-tip", "retry", "old-status", "wrong-ref", "wrong-repo", "pending"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			s.run["conclusion"] = "failure"
			if mode == "pending" {
				s.run["status"], s.run["conclusion"] = "in_progress", nil
			}
			if mode == "wrong-repo" {
				s.combined["repository"].(signalRow)["full_name"] = "a/other"
			}
			if mode == "wrong-ref" {
				s.response = func(op string, w http.ResponseWriter) bool {
					if op != "ref" {
						return false
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/other","object":{"sha":%q,"type":"commit"}}`, baseSHA)
					return true
				}
			}
			s.before = func(op string, n int) {
				if op == "checks" && n == 2 && mode == "retry" {
					s.run["id"] = 82
				}
				if op == "checks" && n == 1 && mode == "new-tip" {
					s.branch = otherSHA
				}
				if op == "status" && mode == "old-status" {
					s.combined["sha"] = otherSHA
				}
			}
			sha, info, err := s.client(t).BaseFailure(t.Context(), "a/b", "main")
			if mode == "pending" {
				if err != nil || sha != baseSHA || info != "" {
					t.Fatal("pending checks are not failures", sha, info, err)
				}
			} else if err == nil || info != "" || sha != "" {
				t.Fatal("stale or mismatched base failure", sha, info, err)
			}
		})
	}
}

func TestStatusPagedReviewAndCombined(t *testing.T) {
	for _, tc := range []string{"ok", "count-changed", "wrong-repo", "wrong-sha", "repeated-context"} {
		t.Run(tc, func(t *testing.T) {
			s := statusServer()
			s.response = func(op string, w http.ResponseWriter) bool {
				if op != "reviews" && op != "status" {
					return false
				}
				first := s.calls[op]%2 == 1
				var rows []signalRow
				if first {
					w.Header().Set("Link", `<https://api.github.com/ignored?page=2>; rel="next", <https://api.github.com/ignored?page=2>; rel="last"`)
					for i := 1; i <= 100; i++ {
						row := signalRow{"id": 100 + i, "context": fmt.Sprintf("legacy-%d", i), "state": "success"}
						if op == "reviews" {
							row = signalRow{"id": 100 + i, "user": signalRow{"id": i}, "commit_id": baseSHA, "state": "APPROVED"}
						}
						rows = append(rows, row)
					}
				} else {
					w.Header().Set("Link", `<https://api.github.com/ignored?page=1>; rel="prev"`)
					if op == "reviews" {
						rows = []signalRow{s.review}
					} else {
						current := signalRow{"id": 201, "context": "legacy-final", "state": "failure", "description": "last result"}
						if tc == "repeated-context" {
							current["context"] = "legacy-1"
						}
						rows = []signalRow{current}
					}
				}
				var result any = rows
				if op == "status" {
					current := signalRow{"total_count": 101, "statuses": rows, "state": "failure", "sha": baseSHA, "repository": signalRow{"id": 4, "full_name": "a/b"}}
					if !first {
						switch tc {
						case "wrong-sha":
							current["sha"] = otherSHA
						case "count-changed":
							current["total_count"] = 100
						case "wrong-repo":
							current["repository"] = signalRow{"full_name": "a/other"}
						}
					}
					result = current
				}
				if err := json.NewEncoder(w).Encode(result); err != nil {
					t.Fatal(err)
				}
				return true
			}
			if tc != "ok" {
				s.noSignal(t)
				return
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if err != nil || got.State != "changes_requested" || !got.ChangesRequested || !got.Failed || !strings.Contains(got.Feedback, "last result") ||
				s.calls["status"] != 4 || s.calls["reviews"] != 4 {
				t.Fatal(got, err, s.calls)
			}
		})
	}
}

func TestStatusReportsLatestMergeability(t *testing.T) {
	for _, unknown := range []bool{true, false} {
		s := statusServer()
		s.run["conclusion"] = "failure"
		if !unknown {
			s.pr["mergeable"] = nil
		}
		s.before = func(op string, n int) {
			if op == "pr" && n == 2 {
				if unknown {
					s.pr["mergeable"] = nil
				} else {
					s.pr["mergeable"] = true
				}
			}
		}
		got, err := s.client(t).Status(t.Context(), "a/b", 8)
		if err != nil || got.State != "failed" || !got.Failed || got.MergeabilityUnknown != unknown || got.Conflict {
			t.Fatal(got, err)
		}
	}
}
