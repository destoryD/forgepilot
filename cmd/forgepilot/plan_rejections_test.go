package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanRejectionsCLI(t *testing.T) {
	const sample = `{"schema_version":10,"mode":"live","paused":true,"tasks":[],
 "goal_plans":[{"repo":"sample/offline","estimate_usd":0.5,"estimated":false,
 "key_digest":"1111111111111111111111111111111111111111111111111111111111111111",
 "request_digest":"2222222222222222222222222222222222222222222222222222222222222222",
 "call":{"time":"2026-01-01T00:00:00Z","name":"规划","stage":"goal","provider":"default","model":"planner",
 "attempt":1,"status":"failed","cost_usd":0,"usage":{"prompt_tokens":0,"completion_tokens":0}},"rejection":"request"}]}`
	prev, args := os.Stdin, os.Args
	t.Cleanup(func() { os.Stdin, os.Args = prev, args })
	path := filepath.Join(t.TempDir(), "state.json")
	check := func(input, flags string, want bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Args = f, append([]string{"forgepilot"}, strings.Fields(flags)...)
		err = run()
		f.Close()
		if (err == nil) != want {
			t.Fatalf("flags=%q want valid=%t, err=%v", flags, want, err)
		}
	}
	const probe = "-check-plan-rejections live"
	replace := func(old, new string) string {
		t.Helper()
		if strings.Count(sample, old) != 1 {
			t.Fatal(old)
		}
		return strings.Replace(sample, old, new, 1)
	}
	for _, reason := range []string{"binding", "unavailable", "request"} {
		check(replace(`"request"`, `"`+reason+`"`), probe, true)
	}
	// A legacy zero-cost receipt remains readable, but cannot prove support.
	old := replace(`,"rejection":"request"`, "")
	check(old, "-check-state live", true)
	check(old, probe, false)
	for _, tc := range [][2]string{
		{`"request"`, `"other"`}, {`"request"`, "null"}, {`"request"`, `""`},
		{`"request"`, `"binding","rejection":"request"`},
		{`"failed"`, `"running"`}, {`"live"`, `"demo"`}, {`"schema_version":10`, `"schema_version":9`},
		{`"cost_usd":0`, `"cost_usd":1`}, {`"cost_usd":0`, `"cost_usd":0,"cache_read_usd":0.5`},
		{`"cost_usd":0,`, ""}, {`"cost_usd":0`, `"cost_usd":null`},
		{`"estimated":false,`, ""}, {`"estimated":false`, `"estimated":null`},
		{`"usage":{"prompt_tokens":0,"completion_tokens":0}`, `"usage":null`},
		{`"prompt_tokens":0,`, ""}, {`"completion_tokens":0`, `"completion_tokens":null`},
		{`"prompt_tokens":0`, `"prompt_tokens":0,"cache_read_tokens":null`},
		{`"estimated":false`, `"estimated":true`}, {`"prompt_tokens":0`, `"prompt_tokens":2`},
		{`"completion_tokens":0`, `"completion_tokens":3`}, {`"estimate_usd":0.5`, `"estimate_usd":0`},
		{`"tasks":[]`, `"tasks":[null]`},
	} {
		check(replace(tc[0], tc[1]), probe, false)
	}
	check(sample+"{}", probe, false)
	for _, args := range []string{"-check-plan-rejections demo", probe + " -doctor", probe + " -check-state live", probe + " extra", probe + " " + probe, probe + " -check-review-stop live"} {
		check(sample, args, false)
	}
}
