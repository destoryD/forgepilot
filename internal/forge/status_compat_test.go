package forge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestStatusCompatChecksIndependentApps(t *testing.T) {
	s := statusServer()
	s.run["app"] = signalRow{"id": 1}
	s.run["check_suite"] = signalRow{"id": 11}
	s.run["conclusion"] = "failure"
	second := signalRow{
		"id": 82, "head_sha": baseSHA, "status": "completed", "name": s.run["name"], "conclusion": "success",
		"app": signalRow{"id": 2}, "check_suite": signalRow{"id": 22},
	}
	s.checks["check_runs"], s.checks["total_count"] = []signalRow{s.run, second}, 2
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err != nil || !got.Failed || got.State != "failed" {
		t.Fatalf("independent Apps with same check display name treated as a rerun: %+v err=%v", got, err)
	}
}

func TestStatusCompatChecksStableSetDifferentOrder(t *testing.T) {
	s := statusServer()
	s.run["conclusion"] = "failure"
	second := signalRow{"id": 82, "head_sha": baseSHA, "status": "completed", "name": "integration", "conclusion": "failure"}
	s.checks["check_runs"], s.checks["total_count"] = []signalRow{s.run, second}, 2
	s.before = func(op string, n int) {
		if op == "checks" && n == 2 {
			s.checks["check_runs"] = []signalRow{second, s.run}
		}
	}
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err != nil || !got.Failed || !strings.Contains(got.Feedback, "integration") {
		t.Fatalf("stable unordered check set was rejected: %+v err=%v", got, err)
	}
}

func TestStatusCompatLastFullReviewPage(t *testing.T) {
	s := statusServer()
	s.response = func(op string, w http.ResponseWriter) bool {
		if op != "reviews" {
			return false
		}
		page := s.calls[op]
		if page > 5 {
			t.Fatalf("unexpected page %d", page)
		}
		links := []string{}
		if page > 1 {
			links = append(links, fmt.Sprintf(`<https://api.github.com/repositories/4/pulls/8/reviews?page=%d&per_page=100>; rel="prev"`, page-1))
		}
		if page < 5 {
			links = append(links, fmt.Sprintf(`<https://api.github.com/repositories/4/pulls/8/reviews?page=%d&per_page=100>; rel="next"`, page+1))
		}
		w.Header().Set("Link", strings.Join(links, ", "))
		rows := make([]signalRow, 100)
		for i := range rows {
			rows[i] = signalRow{"id": (page-1)*100 + i + 1, "state": "APPROVED", "commit_id": baseSHA, "user": signalRow{"id": 17}}
		}
		if err := json.NewEncoder(w).Encode(rows); err != nil {
			t.Fatal(err)
		}
		return true
	}
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err != nil || got.State != "open" || s.calls["reviews"] != 5 {
		t.Fatalf("complete 5-page response rejected: %+v %v calls=%v", got, err, s.calls)
	}
}

func TestStatusCompatBaseFailureDifferentRepository(t *testing.T) {
	s := statusServer()
	s.run["conclusion"] = "failure"
	s.before = func(op string, n int) {
		if op == "status" && n == 2 {
			s.combined["repository"].(signalRow)["id"] = 94
		}
	}
	sha, msg, err := s.client(t).BaseFailure(t.Context(), "a/b", "main")
	if err == nil || sha != "" || msg != "" {
		t.Fatalf("changed immutable repository ID between two observations accepted: sha=%q reason=%q err=%v", sha, msg, err)
	}
}

func TestTrackedTerminalEvidenceParity(t *testing.T) {
	for _, mode := range []string{"zero-merge-sha", "closed-before-merge"} {
		t.Run(mode, func(t *testing.T) {
			s := trackedServer(t, false)
			s.lose = "POST pulls"
			if _, err := s.replay(t); err == nil {
				t.Fatal("expected interruption")
			}
			s.state, s.merged = "closed", true
			s.adjust = func(op string, row map[string]any) {
				if op != "GET pulls" && op != "GET pulls/7" {
					return
				}
				if mode == "zero-merge-sha" {
					row["merge_commit_sha"] = strings.Repeat("0", 40)
				} else {
					row["closed_at"] = "2026-10-04T00:00:00Z"
				}
			}
			got, err := s.replay(t)
			if err == nil || got.Terminal != "" {
				t.Fatalf("recovery accepted evidence that StatusForPaths rejects: %+v %v", got, err)
			}
		})
	}
}

func TestStatusCompatAmbiguousAppReruns(t *testing.T) {
	for _, mode := range []string{"same-app", "unknown-app", "mixed-apps", "bad-id", "changed-app"} {
		t.Run(mode, func(t *testing.T) {
			s := statusServer()
			s.run["app"] = signalRow{"id": 1}
			s.run["conclusion"] = "failure"
			other := signalRow{"id": 82, "head_sha": baseSHA, "status": "queued", "name": "unit", "conclusion": nil, "app": signalRow{"id": 1}}
			rows := []signalRow{s.run, other}
			switch mode {
			case "unknown-app":
				delete(other, "app")
			case "mixed-apps":
				other["app"] = signalRow{"id": 2}
				rows = append(rows, signalRow{"id": 83, "name": "unit", "head_sha": baseSHA, "status": "completed", "conclusion": "success"})
			case "bad-id":
				other["app"] = signalRow{"id": -1}
			case "changed-app":
				rows = rows[:1]
				s.before = func(op string, n int) {
					if op == "checks" && n == 2 {
						s.run["app"] = signalRow{"id": 3}
					}
				}
			}
			s.checks["check_runs"], s.checks["total_count"] = rows, len(rows)
			s.noSignal(t)
		})
	}
}

func TestStatusCompatCombinedContextOrder(t *testing.T) {
	s := statusServer()
	a := signalRow{"id": 32, "state": "error", "context": "lint"}
	b := signalRow{"id": 34, "state": "failure", "context": "test"}
	s.combined["total_count"], s.combined["state"], s.combined["statuses"] = 2, "failure", []signalRow{b, a}
	s.before = func(op string, n int) {
		if op == "status" && n == 2 {
			s.combined["statuses"] = []signalRow{a, b}
		}
	}
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err != nil || !got.Failed || !strings.Contains(got.Feedback, "lint") || !strings.Contains(got.Feedback, "test") {
		t.Fatal("context order changed only", got, err)
	}
}

func TestStatusCompatPageBoundaries(t *testing.T) {
	// At the existing 500 row ceiling a next link or absence of positive
	// pagination evidence must continue to block any automatic reaction.
	for _, links := range []statusLinks{{}, {next: 6, prev: 4}, {prev: 3}, {first: 1}, {last: 6, prev: 4}, {next: 7, prev: 4}} {
		pages := statusPages{seen: 400}
		if next, err := pages.more(100, nil, links); err == nil || next {
			t.Fatal("accepted ambiguous or overflowing pages", links)
		}
	}
	for _, link := range []string{
		`<https://api.github.com/list?page=4&page=6>; rel="prev"`,
		`<https://api.github.com/list?page=4>; rel="prev", <https://api.github.com/list?page=1>; rel="prev"`,
		`<https://api.github.com/list?page=4>; rel="prev next"`,
		`<https://api.github.com/list?page=4>; rel="prev"; rel="next"`,
		`<https://api.github.com/list?page=-4>; rel="prev"`,
	} {
		h := make(http.Header)
		h.Set("Link", link)
		var page statusResponse
		if err := page.checkResponse("GET", &http.Response{StatusCode: 200, Header: h}); err == nil {
			t.Fatal("ambiguous evidence of a last page", link)
		}
	}
}

func TestStatusCompatBaseFailureOptionalRepositoryID(t *testing.T) {
	s := statusServer()
	s.run["conclusion"] = "failure"
	delete(s.combined["repository"].(signalRow), "id")
	sha, msg, err := s.client(t).BaseFailure(t.Context(), "a/b", "main")
	if err != nil || sha != baseSHA || !strings.Contains(msg, "check output") {
		t.Fatal("stable canonical full_name without optional id", sha, msg, err)
	}
}
