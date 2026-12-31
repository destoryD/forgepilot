package agent

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParallelReviewFeedbackContext(t *testing.T) {
	diff := strings.Repeat("补丁", 2000)
	for _, length := range []int{1, 3000, 4095, 4096, MaxFeedbackBytes, MaxFeedbackBytes + 1} {
		feedback := strings.Repeat("a", length)
		task := Task{Feedback: feedback}
		task.IncludePreviousAttempt(diff)
		if !strings.HasPrefix(task.Feedback, feedback) || !utf8.ValidString(task.Feedback) ||
			len(task.Feedback) > max(length, 4096) || length <= 3000 && !strings.Contains(task.Feedback, "补丁") {
			t.Fatalf("invalid previous diff or truncated feedback at %d", length)
		}
		req, err := taskRequest(task)
		if length > MaxFeedbackBytes {
			if !errors.Is(err, ErrTaskContext) {
				t.Fatalf("accepted oversized feedback at %d", length)
			}
		} else if err != nil || req.Feedback != task.Feedback {
			t.Fatalf("changed valid feedback at %d", length)
		}
	}
	for _, invalid := range []string{"bad\x00note", "invalid\xff"} {
		if _, err := taskRequest(Task{Feedback: invalid}); !errors.Is(err, ErrTaskContext) {
			t.Fatal("invalid feedback accepted")
		}
	}
}
