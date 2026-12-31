package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewFeedbackCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prior, args })
	const snapshot = `{"mode":"live","paused":true,"schema_version":10,"tasks":[{
		"id":"abc","repo":"sample/offline","base":"main","branch":"fp/abc",
		"status":"queued","attempt":1,"max_attempts":2,"feedback":"BODY","agent_calls":[{
			"attempt":1,"stage":"review","name":"Reviewer","status":"ok","review_rejected":true,
			"provider":"default","model":"offline","time":"2026-01-01T00:00:00Z"
		}]}]}`
	body := func(s string) string { return strings.Replace(snapshot, "BODY", s, 1) }
	long := body(strings.Repeat("证", 2693) + "OK") // 8081 UTF-8 bytes
	reviewing := strings.Replace(body(""), "queued", "reviewing", 1)
	interrupted := strings.Replace(reviewing, `"tasks":`, `"history":{"abc":[{
		"attempt":1,"status":"reviewing","started_at":"2026-01-01T00:00:00Z","calls":1}]},"tasks":`, 1)
	// An older dispatch reused this attempt number. Its rejection cannot
	// turn the single, successful call from the current one into a refusal.
	outside := strings.Replace(interrupted, `"agent_calls":[`, `"agent_calls":[{
		"attempt":1,"stage":"review","status":"ok","review_rejected":true},`, 1)
	outside = strings.Replace(outside, `"review_rejected":true,`, "", 1)
	file := filepath.Join(t.TempDir(), "snapshot")
	for i, tc := range []struct {
		input, flags string
		ok           bool
	}{
		{long, "live", true},
		{strings.Replace(long, "queued", "cancelled", 1), "live", true},
		{strings.Replace(long, "queued", "closed", 1), "live", false},
		{strings.Replace(long, "queued", "unknown", 1), "live", false},
		{strings.Replace(long, "live", "demo", 1), "live", false},
		{strings.Replace(long, `"review_rejected":true`, `"review_rejected":false`, 1), "live", false},
		{interrupted, "live", true},
		{reviewing, "live", false},
		{outside, "live", false},
		{strings.Replace(outside, `"calls":1`, `"calls":2`, 1), "live", true},
		{strings.Replace(interrupted, `"calls":1`, `"calls":0`, 1), "live", false},
		{strings.Replace(interrupted, `"attempt":1,"stage"`, `"attempt":2,"stage"`, 1), "live", false},
		{body(strings.Repeat("审", 500)), "live", false},
		{strings.Replace(body(strings.Repeat("审", 500)+"!"), "queued", "failed", 1), "live", true},
		{body(strings.Repeat("a", 16<<10)), "live", true},
		{body(strings.Repeat("a", 16<<10+1)), "live", false},
		{long, "demo", false},
		{long, "", false},
		{long, "live -check-review-feedback live", false},
		{long, "live -check-state live", false},
		{long, "live -check-review-decisions live", false},
		{long, "live -check-attempt-settings live", false},
		{long, "live -doctor", false},
		{long, "live extra", false},
	} {
		if err := os.WriteFile(file, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-review-feedback"}, strings.Fields(tc.flags)...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("review feedback check %d, flags %q: %v", i, tc.flags, result)
		}
	}
}
