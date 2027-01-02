package pilot

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestTokenMonthBoundaries(t *testing.T) {
	e, _ := liveHarness(t)
	job := e.db.Tasks[0]
	first := time.Date(2072, 2, 1, 0, 0, 0, 0, time.UTC)
	march := first.AddDate(0, 1, 0)
	e.dayAt(march.Add(-1))
	before := first.Add(-1).Format(time.DateOnly)
	e.db.TokenArchive = &tokenArchive{IncompleteThrough: before, Rows: []tokenBucket{
		{Day: before, Repo: job.Repo, Kind: "task", Calls: 1, Input: 100, Cost: 9},
		{Day: "2072-02-01", Repo: job.Repo, Kind: "task", Calls: 1, Input: 10, Cost: .5},
		{Day: "2072-02-06", Repo: job.Repo, Kind: "planning", Calls: 1, Output: 7, Cost: .25},
	}}
	job.Calls = []CallRecord{
		{Time: first.Add(-1), Status: "ok", Usage: agent.Usage{Input: 200}, Cost: 8},
		{Time: first.In(time.FixedZone("west", -8*3600)), Status: "ok", Usage: agent.Usage{Input: 5}, Cost: .25},
		{Time: march.Add(-1).In(time.FixedZone("east", 8*3600)), Status: "failed", Estimated: true, Cost: .125},
		{Time: first, Status: "simulated", Usage: agent.Usage{Input: 300}, Cost: 7},
	}
	actor := AdminEntry()
	read := func(prior string) (tokenMonth, string) {
		t.Helper()
		v, err := e.TokenMonthView(actor, prior)
		var got tokenMonth
		if err != nil || v.ETag == prior || json.Unmarshal(v.Body, &got) != nil || got.View != "token_month" ||
			!got.Planning || got.Mode != "live" || got.Day != e.db.Day {
			t.Fatalf("bad month snapshot: %+v %v", got, err)
		}
		return got, v.ETag
	}
	got, tag := read("")
	if got.Partial || got.From != "2072-02-01" || got.Day != "2072-02-29" || got.Input != 15 || got.Output != 7 ||
		got.Estimated != 1 || got.Missing != 1 || got.Calls != 4 || got.Archived != 2 || got.Cost != 1.125 {
		t.Fatalf("wrong leap-month charges: %+v", got)
	}
	e.db.TokenArchive.IncompleteThrough = got.From
	e.invalidateView()
	got, tag = read(tag)
	if !got.Partial || got.Cost != 1.125 {
		t.Fatal("month gap dropped amounts or warning", got)
	}
	e.dayAt(march)
	got, _ = read(tag)
	if got.Partial || got.From != "2072-03-01" || got.Calls != 0 || got.Cost != 0 {
		t.Fatal("UTC rollover retained last month's data", got)
	}
}

func TestTokenMonthOverflow(t *testing.T) {
	e, _ := liveHarness(t)
	first := time.Date(2072, 3, 1, 0, 0, 0, 0, time.UTC)
	e.dayAt(first.AddDate(0, 0, 1))
	job := e.db.Tasks[0]
	e.db.TokenArchive = &tokenArchive{Rows: []tokenBucket{
		{Day: "2072-03-01", Kind: "task", Repo: job.Repo, Calls: 1, Input: maxTokenCounter},
	}}
	job.Calls = []CallRecord{{Time: first.AddDate(0, 0, 1), Status: "ok", Usage: agent.Usage{Output: 1}}}
	checkTokenToday(t, e, AdminEntry(), "", tokenToday{Planning: true, Calls: 1, Output: 1})
	if view, err := e.TokenMonthView(AdminEntry(), ""); !errors.Is(err, errTokenToday) || view.Body != nil || view.ETag != "" {
		t.Fatal("unsafe monthly total or validator", err, view)
	}
}
