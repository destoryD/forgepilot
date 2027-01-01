package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReviewInputBytesUsesSerializedChanges(t *testing.T) {
	// Neither full file fits. Each 1024-byte boundary must expand to the
	// nearest complete rune, and JSON escapes change the final byte count.
	prefix, suffix := strings.Repeat("甲", 50000), strings.Repeat("乙", 50000)
	task := Task{
		Title: "检查", Description: "a\nb", Feedback: "keep <this>", Advice: "a & b",
		Allowed: []string{"src/"}, Files: map[string]string{"src/a": prefix + "x" + suffix},
	}
	patch := Proposal{Changes: map[string]string{"src/b": ">\u2028", "src/a": prefix + "<" + suffix}}
	n, err := ReviewInputBytes(task, patch)
	if err != nil {
		t.Fatal(err)
	}
	left, right := strings.Repeat("甲", 342), strings.Repeat("乙", 342)
	want, err := json.Marshal(request{
		Title: task.Title, Description: task.Description, Feedback: task.Feedback, Advice: task.Advice, Allowed: task.Allowed,
		Changes: []change{{"src/a", left + "x" + right, left + "<" + right}, {"src/b", "", ">\u2028"}},
	})
	if err != nil || n != len(want) {
		t.Fatalf("measured %d bytes, expected %d: %v", n, len(want), err)
	}
	if _, err := reviewInput(task, patch, n); err != nil {
		t.Fatal(err)
	}
	if _, err := reviewInput(task, patch, n-1); err != ErrTaskContext {
		t.Fatal("live review exceeded its measured size", err)
	}
}

func TestCheckReviewInputBytesMatchesLiveLimits(t *testing.T) {
	for _, profile := range []Profile{{}, {ContextKiB: 8, Prompt: "关注边界"}, {ContextKiB: 256}} {
		spec, err := profile.taskSpec("review")
		if err != nil {
			t.Fatal(err)
		}
		task := Task{Title: "test"}
		patch := Proposal{Changes: map[string]string{"a": "x"}}
		size, err := ReviewInputBytes(task, patch)
		if err != nil {
			t.Fatal(err)
		}
		patch.Changes["a"] += strings.Repeat("x", spec.userBytes-size)
		for delta := range 2 {
			n, err := ReviewInputBytes(task, patch)
			if err != nil || n != spec.userBytes+delta {
				t.Fatalf("size %d at offset %d from %d: %v", n, delta, spec.userBytes, err)
			}
			var want error
			if delta != 0 {
				want = ErrTaskContext
			}
			if profile.CheckReviewInputBytes(n) != want || profile.CheckTaskContext("review", task, &patch) != want {
				t.Fatalf("live and saved limits for %d KiB at %d bytes", profile.ContextKiB, n)
			}
			patch.Changes["a"] += "x"
		}
	}
	for _, invalid := range []Profile{{PromptTemplate: "pending"}, {ContextKiB: 7}} {
		if err := invalid.CheckReviewInputBytes(100); err == nil || err == ErrTaskContext {
			t.Fatal("invalid profile accepted as a size check", err)
		}
	}
}

func TestReviewInputBytesOverflowAndInvalidInput(t *testing.T) {
	const limit = 256 << 10
	task := Task{Title: "test"}
	patch := Proposal{Changes: map[string]string{"a": "x"}}
	n, err := ReviewInputBytes(task, patch)
	if err != nil {
		t.Fatal(err)
	}
	patch.Changes["a"] += strings.Repeat("x", limit-n)
	if size, err := ReviewInputBytes(task, patch); err != nil || size != limit {
		t.Fatal("exact maximum size", size, err)
	}
	for _, changes := range []map[string]string{
		{"a": patch.Changes["a"] + "x"},
		{"a": strings.Repeat("&", limit/5)},
		{"a": strings.Repeat("x", limit+1)},
		{"a": strings.Repeat("x", limit/2), "b": strings.Repeat("y", limit/2+1)},
	} {
		size, err := ReviewInputBytes(task, Proposal{Changes: changes})
		if err != nil || size != ReviewInputOverflow {
			t.Fatal("oversized request", size, err)
		}
	}
	for _, size := range []int{-1, 0, limit, ReviewInputOverflow} {
		if err := (Profile{ContextKiB: 256}).CheckReviewInputBytes(size); err != ErrTaskContext {
			t.Fatal("invalid size or system prompt omitted", size, err)
		}
	}
	for _, changes := range []map[string]string{nil, {"a": ""}, {"a": "\x00"}, {"a": strings.Repeat("x", limit+1), ".env": "bad"}} {
		if size, err := ReviewInputBytes(task, Proposal{Changes: changes}); size != 0 || err == nil {
			t.Fatal("invalid change measured as an eligible request", size, err)
		}
	}
	task.Feedback = "\x00"
	if size, err := ReviewInputBytes(task, patch); size != 0 || err != ErrTaskContext {
		t.Fatal("invalid task was treated as a size overflow", size, err)
	}
}
