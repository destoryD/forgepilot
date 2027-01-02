package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func checkTokenToday(t *testing.T, e *Engine, actor AccessEntry, prior string, want tokenToday) string {
	t.Helper()
	before := digest(e.db)
	v, err := e.TokenTodayView(actor, prior)
	var got tokenToday
	want.View, want.Mode, want.Day = "token_today", e.db.Mode, e.db.Day
	if err != nil || v.ETag == "" || v.ETag == prior || json.Unmarshal(v.Body, &got) != nil || got != want {
		t.Fatalf("today %s (%v), want %+v", v.Body, err, want)
	}
	if before != digest(e.db) {
		t.Fatal("today read mutated the ledger")
	}
	return v.ETag
}

func TestTokenTodaySettlementRestart(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	e := openPlanning(t, t.TempDir(), f)
	at := now().AddDate(0, 0, 1)
	e.dayAt(at)
	const repo = "test/project"
	if err := e.Create(repo, "private work", ""); err != nil {
		t.Fatal(err)
	}
	// One retired estimate, then a full tail with cached input. All are
	// part of the total, and cache tokens must not be added a second time.
	for i := 0; i <= taskCallLimit; i++ {
		c := CallRecord{Stage: "code", Name: "writer", Model: "private", Provider: "default", Attempt: 1,
			Status: "ok", Cost: .01, Usage: agent.Usage{Input: 6, Output: 2, CacheRead: 2, CacheWrite: 1}}
		if i == 0 {
			c.Status, c.Estimated, c.Usage = "failed", true, agent.Usage{}
		}
		if err := e.recordCall(e.db.Tasks[0].ID, c, 0); err != nil {
			t.Fatal(err)
		}
	}
	req := planningRequest(t, e)
	for _, replay := range []bool{false, true} {
		if p, err := e.DecomposeGoal(t.Context(), req); err != nil || p.Replayed != replay {
			t.Fatal("plan settlement", replay, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending := planningRequest(t, e)
	pending.Key = "unfinished-planning-request"
	if _, _, err := e.startPlan(ctx, cancel, pending); err != nil {
		t.Fatal(err)
	}
	viewer := reportDelegate(t, e, "viewer", repo)
	task := tokenToday{Calls: 101, Missing: 1, Estimated: 1, Archived: 1, Input: 600, Output: 200}
	checkTokenToday(t, e, viewer, "", task)
	admin := tokenToday{Planning: true, Calls: 102, Missing: 1, Estimated: 1, Archived: 1, Input: 800, Output: 280}
	tag := checkTokenToday(t, e, AdminEntry(), "", admin)
	// A running plan only becomes a settled estimated call on recovery.
	// A second boot must not settle it again.
	admin.Calls++
	admin.Missing++
	admin.Estimated++
	for range 2 {
		e, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
		tag = checkTokenToday(t, e, AdminEntry(), tag, admin)
		checkTokenToday(t, e, viewer, "", task)
	}
	e.dayAt(at.AddDate(0, 0, 1))
	checkTokenToday(t, e, AdminEntry(), tag, tokenToday{Planning: true})
	if r := readTokenHistory(t, e, AdminEntry()); len(r.Rows) != 2 || r.Rows[0].Calls != 2 || r.Rows[1].Calls != 101 || f.requests.Load() != 1 {
		t.Fatal("prior day lost or counted a replay", r)
	}
	stale := checkTokenToday(t, e, viewer, "", tokenToday{})
	if err := e.RevokeToken(viewer.ID); err != nil {
		t.Fatal(err)
	}
	if v, err := e.TokenTodayView(viewer, stale); !errors.Is(err, ErrAccountCredentials) || v.ETag != "" || v.Body != nil {
		t.Fatal("stale actor still received a conditional response", v, err)
	}
}

func TestTokenTodayBoundariesAndGaps(t *testing.T) {
	checkTokenToday(t, offline(t), AdminEntry(), "", tokenToday{})
	e, _ := liveHarness(t)
	at := now().UTC().AddDate(0, 0, 1).Truncate(24 * time.Hour)
	e.dayAt(at)
	e.db.Tasks[0].Calls = []CallRecord{
		{Time: at.Add(24*time.Hour - 1).In(time.FixedZone("east", 8*3600)), Status: "failed", Usage: agent.Usage{Input: 9}},
		{Time: at.Add(-1), Status: "ok", Usage: agent.Usage{Input: 80}},
		{Time: at.In(time.FixedZone("west", -8*3600)), Status: "ok", Usage: agent.Usage{Output: 2}},
		{Time: at, Status: "simulated", Usage: agent.Usage{Input: 70}},
	}
	e.db.TokenArchive = &tokenArchive{Rows: []tokenBucket{}, IncompleteThrough: at.Add(-1).Format(time.DateOnly)}
	want := tokenToday{Planning: true, Calls: 2, Input: 9, Output: 2}
	checkTokenToday(t, e, AdminEntry(), "", want)
	if !readTokenHistory(t, e, AdminEntry()).Partial {
		t.Fatal("older history gap should only affect the longer period")
	}
	e.db.TokenArchive.IncompleteThrough = e.db.Day
	want.Partial = true
	checkTokenToday(t, e, AdminEntry(), "", want)
}

func TestTokenTodaySafeInteger(t *testing.T) {
	e, _ := liveHarness(t)
	at := now().AddDate(0, 0, 1)
	e.dayAt(at)
	job := e.db.Tasks[0]
	viewer := reportDelegate(t, e, "viewer", job.Repo)
	b := tokenBucket{Day: e.db.Day, Kind: "task", Repo: job.Repo, Calls: 1, Input: maxTokenCounter}
	e.db.TokenArchive = &tokenArchive{Rows: []tokenBucket{b}}
	checkTokenToday(t, e, AdminEntry(), "", tokenToday{Planning: true, Calls: 1, Archived: 1, Input: maxTokenCounter})
	job.Calls = []CallRecord{{Time: at, Status: "ok", Usage: agent.Usage{Output: 1}}}
	check := func() {
		t.Helper()
		if v, err := e.TokenTodayView(AdminEntry(), ""); !errors.Is(err, errTokenToday) || v.Body != nil || v.ETag != "" {
			t.Fatal("unsafe totals returned", v, err)
		}
	}
	check() // one bucket overflows during the merge
	if !readTokenHistory(t, e, AdminEntry()).Partial {
		t.Fatal("history must still mark the unrepresentable bucket partial")
	}
	r := &e.db.TokenArchive.Rows[0]
	r.Repo = "demo/other"
	check() // two valid buckets exceed the combined token limit
	r.Input, r.Calls, r.Missing = 0, maxTokenCounter, maxTokenCounter
	check() // the same limit applies to calls even without usage
	checkTokenToday(t, e, viewer, "", tokenToday{Calls: 1, Output: 1})
}
