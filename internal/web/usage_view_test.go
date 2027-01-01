package web

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Compare the actual JSON rather than decoding into engine types, which
// could silently accept leaked fields or a missing zero-valued counter.
func checkUsageProjection(t *testing.T, report, usage []byte) {
	t.Helper()
	type object = map[string]any
	var want, got object
	if json.Unmarshal(report, &want) != nil || json.Unmarshal(usage, &got) != nil || want["view"] != "report" {
		t.Fatal("invalid report or usage response")
	}
	labels, ok := got["labels"].([]any)
	if !ok {
		t.Fatal("missing usage labels")
	}
	pick := func(m object, keys ...string) object {
		out := object{}
		for _, key := range keys {
			if v, ok := m[key]; ok {
				out[key] = v
			}
		}
		return out
	}
	used := map[int]bool{}
	receipt := func(c object) object {
		label := pick(c, "stage", "name", "provider", "model")
		idx := slices.IndexFunc(labels, func(x any) bool { return reflect.DeepEqual(x, label) })
		if idx < 0 {
			t.Fatal("missing public call label")
		}
		used[idx] = true
		out := pick(c, "time", "status", "cost_usd", "estimated", "fallback", "review_rejected")
		u := c["usage"].(object)
		out["label"], out["input"], out["output"] = float64(idx), u["prompt_tokens"], u["completion_tokens"]
		for _, key := range []string{"read", "write"} {
			if v, ok := u["cache_"+key+"_tokens"]; ok {
				out[key] = v
			}
		}
		return out
	}
	want["view"], want["labels"] = "usage", labels
	tasks := want["tasks"].([]any)
	for i, item := range tasks {
		task := item.(object)
		calls, _ := task["agent_calls"].([]any)
		compact := make([]any, len(calls))
		for j, c := range calls {
			compact[j] = receipt(c.(object))
		}
		row := pick(task, "id", "repo", "created_at", "status", "cost_usd")
		row["agent_calls"] = compact
		tasks[i] = row
	}
	plans, _ := want["planning_calls"].([]any)
	for i, item := range plans {
		plan := item.(object)
		plans[i] = object{"repo": plan["repo"], "estimated": plan["estimated"], "call": receipt(plan["call"].(object))}
	}
	if len(used) != len(labels) {
		t.Fatal("usage included duplicate or inaccessible labels")
	}
	for key, value := range want {
		if !reflect.DeepEqual(value, got[key]) {
			t.Fatalf("usage differs from the authorized report in %s", key)
		}
	}
	if len(want) != len(got) {
		t.Fatal("unexpected usage fields")
	}
}

func TestUsageViewHTTP(t *testing.T) {
	const repo, private = "demo/checkout", "demo/private"
	tasks := reportEncodingTasks(repo, 2)
	tasks[1].Repo = private
	for i := range tasks[1].Calls {
		tasks[1].Calls[i].Model = "other-model"
	}
	first := tasks[0].Calls
	first[0].Usage = agent.Usage{Input: 12, Output: 1}
	if err := json.Unmarshal([]byte(`{"prompt_tokens":12,"completion_tokens":1,"cache_read_tokens":0}`), &first[1].Usage); err != nil {
		t.Fatal(err)
	}
	first[2].Fallback, first[2].Estimated = true, true
	first[3].Stage, first[3].ReviewRejected = "review", true
	first[4].Usage.CacheWrite = 20
	plans := make([]map[string]any, 64)
	for i := range plans {
		plans[i] = map[string]any{
			"key_digest": fmt.Sprintf("%064x", i+1), "request_digest": fmt.Sprintf("%064x", i+100),
			"repo": repo, "estimate_usd": .25, "estimated": i%2 == 0,
			"call": pilot.CallRecord{Time: first[i%len(first)].Time, Stage: "goal", Name: "规划", Attempt: 1,
				Model: "private-planner", Provider: "default", Status: "failed", Cost: .125},
		}
	}
	e := reportEncodingEngine(t, repo, private, map[string]any{
		"tasks": tasks, "goal_plans": plans, "spent_usd": 9.5, "repo_spend": map[string]float64{repo: 8, private: 1},
	})
	get := goalReader(t, Handler(e, fixtureRoot))
	const path = "state?view=usage"
	get(fixtureRoot, path+"&repo="+repo, "", 400)
	get(fixtureRoot, "v1/"+path+"&view=report", "", 400)
	check := func(key, prior string, admin, scoped bool) string {
		t.Helper()
		res := get(key, path, prior, 200)
		tag := res.Header().Get("ETag")
		get(key, "v1/"+path, tag, 304)
		report := get(key, "state?view=report", tag, 200)
		if res.Header().Get("X-State-Tag") != report.Header().Get("X-State-Tag") ||
			strings.HasPrefix(tag, `"admin.usage.`) != admin {
			t.Fatal("usage lost the report's state generation or scope")
		}
		checkUsageProjection(t, report.Body.Bytes(), res.Body.Bytes())
		raw := res.Body.String()
		if strings.Contains(raw, "private-planner") != admin || strings.Contains(raw, `"planning_at_cap":true`) != admin ||
			strings.Contains(raw, private) == scoped || strings.Contains(raw, "other-model") == scoped {
			t.Fatal("usage did not respect planning and repository permissions")
		}
		return tag
	}
	// Narrow the same user's grant. The prior session must fail even on a
	// conditional request and the new one must not reuse its old dictionary.
	input := pilot.AccountInput{Username: "usage-reader", Name: "Usage", Role: "viewer"}
	code, account, err := e.InviteAccount(input)
	if err != nil {
		t.Fatal(err)
	}
	const password = "copper willow across the orchard"
	if err = e.ActivateAccount(code, password); err != nil {
		t.Fatal(err)
	}
	login := func() string {
		t.Helper()
		session, _, err := e.LoginAccount(account.Username, password)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	wide := login()
	rootTag := check(fixtureRoot, "", true, false)
	wideTag := check(wide, rootTag, false, false)
	input.Repositories = &[]string{repo}
	if _, err := e.UpdateAccount(account.ID, e.AccountList()[0].Revision, input); err != nil {
		t.Fatal(err)
	}
	get(wide, path, wideTag, 401)
	check(login(), wideTag, false, true)
}
