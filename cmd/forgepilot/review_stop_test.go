package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewStopCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prior, args })
	const snapshot = `{"mode":"live","paused":true,"schema_version":10,
		"tasks":[{"id":"abc","repo":"sample/offline","base":"main","branch":"fp/abc",
		"status":"failed","attempt":1,"max_attempts":2,"error":"stopped","review_stop":"capacity"}]}`
	repair := strings.Replace(snapshot, `"status":`, `"reserved_pr":true,"pr_number":7,
		"head":"2222222222222222222222222222222222222222","pr_url":"https://github.com/sample/offline/pull/7","status":`, 1)
	file := filepath.Join(t.TempDir(), "snapshot")
	for i, tc := range []struct {
		input, flags string
		ok           bool
	}{
		{snapshot, "live", true},
		{repair, "live", true},
		{strings.Replace(snapshot, "capacity", "service", 1), "live", true},
		{strings.Replace(snapshot, `,"review_stop":"capacity"`, "", 1), "live", false},
		{strings.Replace(snapshot, `"capacity"`, "null", 1), "live", false},
		{strings.Replace(snapshot, "capacity", "unknown", 1), "live", false},
		{strings.Replace(snapshot, "failed", "queued", 1), "live", false},
		{strings.Replace(snapshot, "live", "demo", 1), "live", false},
		{strings.Replace(snapshot, "10", "9", 1), "live", false},
		{snapshot + "{}", "live", false},
		{snapshot, "demo", false},
		{snapshot, "live -check-review-stop live", false},
		{snapshot, "live -check-review-completion live", false},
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
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-review-stop"}, strings.Fields(tc.flags)...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("review stop check %d, flags %q: %v", i, tc.flags, result)
		}
	}
}
