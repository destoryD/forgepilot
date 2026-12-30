package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanReceiptsCLI(t *testing.T) {
	prior, args := os.Stdin, os.Args
	defer func() { os.Stdin, os.Args = prior, args }()
	// Fixed ID calculated independently of the controller's scanTaskID.
	const id = "9c5587bcbc8e9225"
	raw := `{"mode":"demo","paused":true,"schema_version":10,"tasks":[{"id":"` + id +
		`","repo":"demo/checkout","base":"main","branch":"fp/example","status":"queued","max_attempts":2,` +
		`"source":"todo","key":"` + strings.Repeat("d", 64) + `"}],"scan_receipts":[{"key_digest":"` +
		strings.Repeat("a", 64) + `","request_digest":"` + strings.Repeat("b", 64) + `","batch_id":"` +
		strings.Repeat("c", 24) + `","task_ids":["` + id + `"]}]}`
	for _, tc := range []struct {
		input, mode string
		extra       []string
		ok          bool
	}{
		{raw, "demo", nil, true},
		{strings.Replace(raw, `"demo"`, `"live"`, 1), "live", nil, true},
		{raw, "live", nil, false},
		{raw, "", nil, false},
		{raw, "demo", []string{"-check-state", "demo"}, false},
		{raw, "demo", []string{"-doctor"}, false},
		{raw, "demo", []string{"extra"}, false},
		{strings.ReplaceAll(raw, id, "1234567890abcdef"), "demo", nil, false},
		{strings.Replace(raw, "queued", "unknown", 1), "demo", nil, false},
		{`{"mode":"demo","schema_version":10,"paused":true,"tasks":[]}`, "demo", nil, false},
	} {
		name := filepath.Join(t.TempDir(), "snapshot")
		if err := os.WriteFile(name, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = input, append([]string{"forgepilot", "-check-scan-receipts", tc.mode}, tc.extra...)
		result := run()
		input.Close()
		if (result == nil) != tc.ok {
			t.Fatalf("scan receipt CLI mode %q, args %v: %v", tc.mode, tc.extra, result)
		}
	}
}
