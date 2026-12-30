package pilot

import (
	"slices"
	"strings"
	"time"
)

// A later patch passed independent review. Publication, merge and the
// outcome in production are separate questions.
type KnowledgeLesson struct {
	Category        string    `json:"category"`
	FailedAttempt   int       `json:"failed_attempt"`
	ReviewedAttempt int       `json:"reviewed_attempt"`
	ReviewedAt      time.Time `json:"reviewed_at"`
}

// This private snapshot owns its slices. Only the public row is returned.
type lessonSnapshot struct {
	row  KnowledgeHistory
	text []string
}

// Resolve evidence, grants and loaded credentials under the engine lock.
// Keep immutable strings alone for the larger scans after releasing it.
func (e *Engine) captureLesson(r Repo, t *Task) (lessonSnapshot, bool) {
	rows := e.db.History[t.ID]
	if e.db.Mode != "live" || len(rows) < 2 {
		return lessonSnapshot{}, false
	}
	lesson := latestLesson(rows, t.Calls)
	if lesson == nil || changedPathScope(r, t) {
		return lessonSnapshot{}, false
	}
	text := []string{t.Title, t.Description, t.Summary, t.Feedback, t.Error, t.Diff}
	blocked := func(path string) bool { return !indexPath(path) || !allowed(r, path) }
	for _, paths := range [][]string{t.Files, t.PathInfo.Origin, t.PathInfo.Published} {
		if slices.ContainsFunc(paths, blocked) {
			return lessonSnapshot{}, false
		}
		text = append(text, paths...)
	}
	for _, a := range rows {
		// A filtered summary is stored as an empty string. Missing text
		// or a clipped patch cannot be screened against today's scope.
		if a.Hidden || a.Truncated || a.Diff != "" && strings.TrimSpace(a.Summary) == "" || slices.ContainsFunc(a.Files, blocked) {
			return lessonSnapshot{}, false
		}
		text = append(text, a.Files...)
		text = append(text, a.Summary, a.Review, a.Failure)
		if a.Diff != t.Diff {
			text = append(text, a.Diff)
		}
	}
	for _, c := range t.Calls {
		text = append(text, c.Name, c.Provider, c.Model)
	}
	for _, event := range t.Logs {
		text = append(text, event.Message)
	}
	if slices.ContainsFunc(text, e.containsModelCredential) {
		return lessonSnapshot{}, false
	}
	row := knowledgeRow(t, r, true)
	row.Lesson = lesson
	return lessonSnapshot{row, text}, true
}

// A hidden attempt must not contribute even to the count of another page.
func (s lessonSnapshot) visible(r Repo) bool {
	for _, text := range s.text {
		if text == privateText || attemptSensitive.MatchString(text) || namesExcludedPath(r, text) {
			return false
		}
	}
	return true
}

func latestLesson(rows []AttemptRecord, remaining []CallRecord) *KnowledgeLesson {
	// Replay, interrupted and partial attempts still consume their own
	// calls. Attempt numbers may repeat. Use storage order, as AttemptViews
	// does, and never reinterpret an older row after losing its boundary.
	var reviewed *AttemptRecord
	for i := len(rows) - 1; i >= 0; i-- {
		a := &rows[i]
		batch, older := a.takeCalls(remaining)
		remaining = older
		if a.Calls != len(batch) {
			return nil
		}
		if a.Replay || a.Simulated || a.PRRechecked || a.Attempt < 1 || a.Finished.IsZero() ||
			len(batch) == 0 || len(a.Files) == 0 || strings.TrimSpace(a.Diff) == "" {
			continue
		}
		var coded, attempted, accepted, rejected bool
		for _, c := range batch {
			switch c.Stage {
			case "code":
				coded = coded || c.Status == "ok"
			case "review":
				attempted = true
				if c.Status == "ok" {
					if c.ReviewRejected {
						rejected = true
					} else {
						accepted = true
					}
				}
			}
		}
		if a.Review != "" {
			if reviewed == nil && strings.TrimSpace(a.Review) != "" && accepted && !rejected && (coded || a.ReviewSource != 0) {
				reviewed = a
			}
			continue
		}
		if reviewed == nil || a.PR != 0 || a.Status != "failed" && a.Status != "retry" {
			continue
		}
		// Failure labels alone may describe a provider outage. Test failure
		// identifies the stage only. A reviewer must have explicitly refused.
		if a.Failure == "测试失败" && coded && !attempted || a.Failure == "审查未通过" && rejected {
			return &KnowledgeLesson{Category: a.Failure, FailedAttempt: a.Attempt,
				ReviewedAttempt: reviewed.Attempt, ReviewedAt: reviewed.Finished.UTC()}
		}
	}
	return nil
}
