package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestUsageViewProjection(t *testing.T) {
	e := offline(t)
	e.db.Mode = "live"
	at := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	// Read through the receipt decoder so an explicit zero has real provenance.
	var read, write agent.Usage
	if err := json.Unmarshal([]byte(`{"prompt_tokens":20,"completion_tokens":5,"cache_read_tokens":0}`), &read); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"prompt_tokens":20,"completion_tokens":5,"cache_write_tokens":0}`), &write); err != nil {
		t.Fatal(err)
	}
	c := CallRecord{Time: at, Status: "ok", Stage: "review", Name: "reviewer", Provider: "primary", Model: "same",
		Usage: read, Cost: .125, Fallback: true, ReviewRejected: true, Duration: 500, Attempt: 2}
	next := c
	next.Provider, next.Usage, next.ReviewRejected, next.Fallback = "secondary", write, false, false
	next.Estimated = true
	last := c
	last.Usage, last.ReviewRejected, last.Fallback = agent.Usage{Input: 20, Output: 5}, false, false
	e.db.Tasks = []*Task{
		{ID: "b", Repo: "demo/checkout", Base: "main", Status: "merged", Created: at, Title: "omitted",
			Cost: .375, Calls: []CallRecord{c, next, last}},
		{ID: "a", Repo: "demo/checkout", Base: "main", Status: "queued", Created: at},
	}
	e.db.Plans = []planReceipt{{PlanRecord: PlanRecord{Repo: "demo/checkout", Estimate: .75,
		Call: CallRecord{Time: at, Stage: "goal", Status: "failed", Cost: .25, CacheReadUSD: .01,
			Usage: agent.Usage{Input: 6, CacheRead: 3, CacheWrite: 2}}}}}
	view, err := e.StateView(AdminEntry(), "usage", "")
	if err != nil {
		t.Fatal(err)
	}
	// Check wire keys as well as values. In particular empty arrays, label
	// zero, empty strings and a missing cache field cannot be interchanged.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(view.Body, &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"view": `"usage"`,
		"labels": `[
			{"stage":"review","name":"reviewer","provider":"primary","model":"same"},
			{"stage":"review","name":"reviewer","provider":"secondary","model":"same"},
			{"stage":"goal","name":"","provider":"","model":""}]`,
		"tasks": `[
			{"id":"b","repo":"demo/checkout","created_at":"2026-12-31T23:59:59Z","status":"merged","cost_usd":0.375,"agent_calls":[
				{"label":0,"time":"2026-12-31T23:59:59Z","status":"ok","cost_usd":0.125,"input":20,"output":5,"read":0,"fallback":true,"review_rejected":true},
				{"label":1,"time":"2026-12-31T23:59:59Z","status":"ok","cost_usd":0.125,"input":20,"output":5,"write":0,"estimated":true},
				{"label":0,"time":"2026-12-31T23:59:59Z","status":"ok","cost_usd":0.125,"input":20,"output":5}]},
			{"id":"a","repo":"demo/checkout","created_at":"2026-12-31T23:59:59Z","status":"queued","cost_usd":0,"agent_calls":[]}]`,
		"planning_calls": `[{"repo":"demo/checkout","estimated":false,
			"call":{"label":2,"time":"2026-12-31T23:59:59Z","status":"failed","cost_usd":0.25,"input":6,"output":0,"read":3,"write":2}}]`,
	} {
		var got, expected any
		if json.Unmarshal(fields[key], &got) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("unexpected %s: %s", key, fields[key])
		}
	}
}

func TestUsageViewRedactionAndScope(t *testing.T) {
	e := offline(t)
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: "demo/other", Base: "main"})
	reader := reportDelegate(t, e, "viewer", "demo/checkout")
	e.SetProviderKeys(map[string]string{"primary": "fixture-private-model"})
	e.db.Mode = "live"
	e.db.Day = now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	e.db.Spent = .75
	e.db.RepoSpend = map[string]float64{"demo/checkout": .25, "demo/other": .5}
	a := CallRecord{Stage: "code", Name: "dev", Model: "fixture-private-model", Status: "ok"}
	b := a
	b.Model = "token=fixture-sensitive"
	hidden := CallRecord{Stage: "review", Name: "old-role", Model: "old-model", Provider: "old-provider", Status: "ok", ReviewRejected: true}
	e.db.Tasks = []*Task{
		{ID: "outside", Repo: "demo/other", Base: "main", Calls: []CallRecord{{Model: "outside-model"}}},
		{ID: "visible", Repo: "demo/checkout", Base: "main", Calls: []CallRecord{a, b}},
		{ID: "changed", Repo: "demo/checkout", Base: "old", Calls: []CallRecord{hidden}},
	}
	e.db.Plans = make([]planReceipt, planHistoryLimit)
	for i := range e.db.Plans {
		e.db.Plans[i].Repo = "demo/checkout"
		e.db.Plans[i].Estimated = true
		e.db.Plans[i].Call = CallRecord{Status: "failed", Stage: "goal", Name: "planner", Model: b.Model}
	}
	e.db.Plans[0].Call = CallRecord{Status: "running", Stage: "goal", Model: "working-model"}
	read := func(actor AccessEntry, prefix string) usageView {
		t.Helper()
		full, err := e.StateView(actor, "report", "")
		if err != nil {
			t.Fatal(err)
		}
		out, err := e.StateView(actor, "usage", full.ETag)
		var result usageView
		if err != nil || json.Unmarshal(out.Body, &result) != nil || out.StateTag != full.StateTag || !strings.HasPrefix(out.ETag, prefix) {
			t.Fatal("usage should share the state generation but not the report validator", err)
		}
		for _, word := range []string{"fixture-", "old-", "working-model", "review_rejected"} {
			if bytes.Contains(out.Body, []byte(word)) {
				t.Fatal("included private or unsettled fields", word)
			}
		}
		return result
	}
	scoped := read(reader, `"usage.`)
	want := []usageLabel{{Stage: "code", Name: "dev", Model: privateText}, {Name: privateText, Provider: privateText, Model: privateText}}
	if !reflect.DeepEqual(scoped.Labels, want) || scoped.Planning != nil || scoped.PlanningAtCap ||
		len(scoped.Tasks) != 2 || scoped.Tasks[0].Calls[0].Label != 0 || scoped.Tasks[0].Calls[1].Label != 0 || scoped.Tasks[1].Calls[0].Label != 1 ||
		len(scoped.Repos) != 1 || scoped.Repos[0] != "demo/checkout" || len(scoped.RepoLimits) != 1 ||
		scoped.RepoLimits["demo/checkout"].Spent != .25 || scoped.Spent != .25 {
		t.Fatal("wrong scoped labels, tasks or ledger", scoped)
	}
	admin := read(AdminEntry(), `"admin.usage.`)
	if admin.Planning == nil || len(*admin.Planning) != planHistoryLimit-1 || !admin.PlanningAtCap || !(*admin.Planning)[0].Estimated ||
		admin.Labels[(*admin.Planning)[0].Call.Label].Model != privateText || admin.Spent != .75 {
		t.Fatal("wrong settled planning scope or totals")
	}
	if e.db.Tasks[1].Calls[0] != a || e.db.Tasks[1].Calls[1] != b || e.db.Tasks[2].Calls[0] != hidden || e.db.Plans[1].Call.Model != b.Model {
		t.Fatal("usage projection changed retained calls")
	}
}

func TestUsageViewCurrentGrant(t *testing.T) {
	e := offline(t)
	activateFixture(t, e)
	_, session := loginFixture(t, e, testPhrase)
	reader := reportDelegate(t, e, "viewer")
	e.db.Mode = "live"
	admin, err := e.StateView(AdminEntry(), "usage", "")
	if err != nil || !bytes.Contains(admin.Body, []byte(`"labels":[]`)) || !bytes.Contains(admin.Body, []byte(`"tasks":[]`)) ||
		!bytes.Contains(admin.Body, []byte(`"planning_calls":[]`)) || bytes.Contains(admin.Body, []byte("planning_at_cap")) {
		t.Fatal("missing empty collections", err)
	}
	for _, actor := range []AccessEntry{reader, session} {
		view, err := e.StateView(actor, "usage", admin.ETag)
		if err != nil || view.ETag == admin.ETag || view.Body == nil || bytes.Contains(view.Body, []byte("planning_calls")) {
			t.Fatal("private planner validator reused for delegate", err)
		}
		same, err := e.StateView(actor, "usage", view.ETag)
		if err != nil || same.Body != nil || same.ETag != view.ETag || same.StateTag != view.StateTag {
			t.Fatal("missing conditional usage response", err)
		}
	}
	e.db.Mode = "demo"
	if err := e.LogoutAccount(session, false); err != nil {
		t.Fatal(err)
	}
	if err := e.RevokeToken(reader.ID); err != nil {
		t.Fatal(err)
	}
	current, err := e.StateView(AdminEntry(), "usage", "")
	if err != nil || bytes.Contains(current.Body, []byte("planning_calls")) {
		t.Fatal("unexpected demo planner scope", err)
	}
	for _, actor := range []AccessEntry{reader, session} {
		for _, prior := range []string{"", current.ETag} {
			out, err := e.StateView(actor, "usage", prior)
			if !errors.Is(err, ErrAccountCredentials) || out.Body != nil || out.ETag != "" || out.StateTag != "" {
				t.Fatal("expected grant revalidation before conditional lookup", err)
			}
		}
	}
}
