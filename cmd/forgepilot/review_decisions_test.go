package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewDecisionsCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prior, args })
	const raw = `{"mode":"live","paused":true,"schema_version":10,"tasks":[{
		"id":"abc","repo":"sample/offline","base":"main","branch":"fp/abc",
		"status":"failed","attempt":1,"max_attempts":2,"agent_calls":[{
			"attempt":1,"stage":"review","name":"Reviewer","status":"ok","review_rejected":true,
			"provider":"default","model":"offline","time":"2026-01-01T00:00:00Z"
		}]}]}`
	file := filepath.Join(t.TempDir(), "snapshot")
	for _, tc := range []struct {
		input, mode string
		extra       []string
		ok          bool
	}{
		{raw, "live", nil, true},
		{strings.Replace(raw, `"status":"ok"`, `"status":"ok","fallback":true`, 1), "live", nil, true},
		{strings.Replace(raw, `"review_rejected":true,`, "", 1), "live", nil, false},
		{strings.Replace(raw, `"review_rejected":true`, `"review_rejected":false`, 1), "live", nil, false},
		{strings.Replace(raw, "failed", "unknown", 1), "live", nil, false},
		{strings.Replace(raw, "live", "demo", 1), "live", nil, false},
		{raw, "demo", nil, false},
		{raw, "", nil, false},
		{raw, "live", []string{"-check-review-decisions", "live"}, false},
		{raw, "live", []string{"-check-state", "live"}, false},
		{raw, "live", []string{"-check-scan-receipts", "live"}, false},
		{raw, "live", []string{"-doctor"}, false},
		{raw, "live", []string{"extra"}, false},
	} {
		if err := os.WriteFile(file, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-review-decisions", tc.mode}, tc.extra...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("review decision CLI mode %q, args %v: %v", tc.mode, tc.extra, result)
		}
	}
}
