package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewCompletionCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prior, args })
	const snapshot = `{"mode":"live","paused":true,"schema_version":10,
		"history":{"abc":[{"attempt":1,"status":"reviewing","started_at":"2026-01-01T00:00:00Z","calls":1}]},
		"tasks":[{"id":"abc","repo":"sample/offline","base":"main","branch":"fp/abc",
			"status":"reviewing","attempt":1,"max_attempts":2,"agent_calls":[{
			"attempt":1,"stage":"review","name":"Reviewer","status":"ok",
			"provider":"default","model":"offline","time":"2026-01-01T00:00:00Z"
		}]}]}`
	priorRejection := strings.Replace(snapshot, `"agent_calls":[`, `"agent_calls":[{
		"attempt":1,"stage":"review","name":"Other","status":"ok","review_rejected":true},`, 1)
	inflight := strings.Replace(snapshot, `"tasks":`, `"inflight_calls":[{
		"task_id":"abc","repo":"sample/offline","attempt":1,"attempt_started_at":"2026-01-01T00:00:00Z",
		"started_at":"2026-01-01T00:00:00Z","name":"审查","stage":"review","slot":"reviewer",
		"provider":"default","model":"offline","estimate_usd":0.1}],"tasks":`, 1)
	file := filepath.Join(t.TempDir(), "snapshot")
	for i, tc := range []struct {
		input, flags string
		ok           bool
	}{
		{snapshot, "live", true},
		{priorRejection, "live", true},
		{strings.Replace(priorRejection, `"calls":1`, `"calls":2`, 1), "live", false},
		{inflight, "live", false},
		{strings.Replace(snapshot, `"calls":1`, `"calls":0`, 1), "live", false},
		{strings.Replace(snapshot, `"calls":1`, `"calls":2`, 1), "live", false},
		{strings.Replace(snapshot, `"calls":1`, `"calls":1,"failure":"failed"`, 1), "live", false},
		{strings.Replace(snapshot, `"calls":1`, `"calls":1,"files":["a"],"review":"ok"`, 1), "live", true},
		{strings.Replace(snapshot, `"attempt":1,"stage"`, `"attempt":2,"stage"`, 1), "live", false},
		{strings.Replace(snapshot, `"ok"`, `"failed"`, 1), "live", false},
		{strings.Replace(snapshot, `"review"`, `"code"`, 1), "live", false},
		{strings.Replace(snapshot, `"live"`, `"demo"`, 1), "live", false},
		{snapshot + "{}", "live", false},
		{snapshot, "demo", false},
		{snapshot, "live -check-review-completion live", false},
		{snapshot, "live -check-review-feedback live", false},
		{snapshot, "live -check-state live", false},
		{snapshot, "live -doctor", false},
		{snapshot, "live extra", false},
	} {
		if err := os.WriteFile(file, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-review-completion"}, strings.Fields(tc.flags)...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("review completion check %d, flags %q: %v", i, tc.flags, result)
		}
	}
}
