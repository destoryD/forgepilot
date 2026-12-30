package forge

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestStatusCIUnexplained(t *testing.T) {
	for _, tc := range []struct {
		name, conclusion, title, summary, state, description string
		unexplained                                          bool
	}{
		{"empty", "failure", "", "", "", "", true},
		{"whitespace", "failure", " \n", "\u3000", "failure", "\t", true},
		{"title", "failure", "compilation failed", "", "", "", false},
		{"summary", "failure", "", "wrong result", "", "", false},
		{"startup", "startup_failure", "setup", "runner failed to start", "", "", true},
		{"startup-and-context", "startup_failure", "setup", "", "error", "", true},
		{"timeout", "timed_out", "", "", "failure", "", false},
		{"error-only", "success", "passed", "", "error", "", true},
		{"pending-does-not-explain", "failure", "", "", "pending", "in progress", true},
		{"context-diagnosis", "startup_failure", "", "", "failure", "check formatting", false},
		{"error-diagnosis", "failure", "", "", "error", "test suite failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := statusServer()
			s.run["conclusion"] = tc.conclusion
			s.run["output"] = signalRow{"title": tc.title, "summary": tc.summary}
			if tc.state != "" {
				s.combined["state"], s.combined["total_count"] = "failure", 1
				if tc.state == "pending" {
					s.combined["state"] = "pending"
				}
				s.combined["statuses"] = []signalRow{{"context": "legacy", "state": tc.state, "description": tc.description}}
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if err != nil || got.State != "failed" || !got.Failed || got.CIUnexplained != tc.unexplained ||
				got.Feedback == "" || s.calls["pr"] != 2 || s.calls["checks"] != 2 || s.calls["status"] != 2 {
				t.Fatal(got, err, s.calls)
			}
		})
	}
}

func TestStatusCIUnexplainedIndependentSignals(t *testing.T) {
	s := statusServer()
	got, err := s.client(t).Status(t.Context(), "a/b", 8)
	if err != nil || got.Failed || got.CIUnexplained || got.State != "open" || s.calls["checks"] != 1 {
		t.Fatal(got, err, s.calls)
	}
	for _, signal := range []string{"success", "startup_failure", "failure", "timed_out", "rerun"} {
		t.Run(signal, func(t *testing.T) {
			s := statusServer()
			s.pr["mergeable"] = false
			s.reviews = []signalRow{s.review}
			s.run["app"], s.run["conclusion"], s.run["output"] = signalRow{"id": 1}, "failure", nil
			other := signalRow{"id": 82, "app": signalRow{"id": 2}, "head_sha": baseSHA, "name": s.run["name"],
				"status": "completed", "conclusion": signal, "output": signalRow{"title": "separate check"}}
			if signal == "timed_out" {
				other["output"] = nil
			}
			if signal == "rerun" {
				other["app"], other["conclusion"] = s.run["app"], "success"
			}
			s.checks["total_count"], s.checks["check_runs"] = 2, []signalRow{s.run, other}
			s.before = func(op string, n int) {
				if op == "checks" && n == 2 {
					s.checks["check_runs"] = []signalRow{other, s.run}
				}
			}
			got, err := s.client(t).Status(t.Context(), "a/b", 8)
			if signal == "rerun" {
				if !errors.Is(err, errChanged) || got != (Status{}) {
					t.Fatal("ambiguous rerun", got, err)
				}
				return
			}
			if err != nil || got.State != "conflict" || !got.Conflict || !got.ChangesRequested || !got.Failed ||
				got.CIUnexplained != (signal == "success" || signal == "startup_failure") ||
				!strings.Contains(got.Feedback, "unit") || !strings.Contains(got.Feedback, "Please fix") {
				t.Fatal(got, err)
			}
		})
	}
}

func TestStatusCIUnexplainedBeyondExcerpt(t *testing.T) {
	for _, source := range []string{"checks", "status"} {
		for _, mode := range []string{"blank", "diagnosis", "changed", "changed-among-many"} {
			t.Run(source+"/"+mode, func(t *testing.T) {
				s := statusServer()
				// Fill the feedback on page one with failures that have only
				// names. The last diagnostic is on page two, outside the excerpt.
				s.before = func(op string, n int) {
					if op != source {
						return
					}
					first, last := 1, 100
					if n%2 == 0 {
						first, last = 101, 101
					}
					var rows []signalRow
					for i := first; i <= last; i++ {
						name := fmt.Sprintf("ci-%03d-%s", i, strings.Repeat("x", 48))
						detail := ""
						if i == 101 && (mode == "diagnosis" || n == 4 && strings.HasPrefix(mode, "changed")) {
							detail = "last diagnostic"
						}
						if i == 1 && mode == "changed-among-many" {
							detail = "stable diagnostic"
						}
						if op == "checks" {
							rows = append(rows, signalRow{"id": i, "name": name, "head_sha": baseSHA, "status": "completed",
								"conclusion": "failure", "output": signalRow{"summary": detail}})
						} else {
							rows = append(rows, signalRow{"id": i, "context": name, "state": "failure", "description": detail})
						}
					}
					if op == "checks" {
						s.checks["total_count"], s.checks["check_runs"] = 101, rows
					} else {
						s.combined["state"], s.combined["total_count"], s.combined["statuses"] = "failure", 101, rows
					}
				}
				got, err := s.client(t).Status(t.Context(), "a/b", 8)
				if s.calls[source] != 4 || s.calls["pr"] != 2 {
					t.Fatal("wrong observation count", s.calls)
				}
				if strings.HasPrefix(mode, "changed") {
					if !errors.Is(err, errChanged) || got != (Status{}) {
						t.Fatal("accepted inconsistent observations", got.State, err)
					}
				} else if err != nil || !got.Failed || got.CIUnexplained != (mode == "blank") ||
					got.Feedback == "" || strings.Contains(got.Feedback, "last diagnostic") {
					t.Fatal(got.State, got.CIUnexplained, err)
				}
			})
		}
	}
}

func TestBaseFailureKeepsUndiagnosedFailures(t *testing.T) {
	for _, conclusion := range []string{"failure", "startup_failure"} {
		s := statusServer()
		s.run["conclusion"], s.run["output"] = conclusion, nil
		sha, msg, err := s.client(t).BaseFailure(t.Context(), "a/b", "main")
		if err != nil || sha != baseSHA || msg != "unit:" || s.calls["checks"] != 2 {
			t.Fatal(conclusion, sha, msg, err)
		}
	}
}
