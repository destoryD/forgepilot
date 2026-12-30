package pilot

import (
	"slices"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestAttemptViewsRecoveryHasOnlySettledCalls(t *testing.T) {
	e, _ := liveHarness(t)
	ctx, job := callJob(t, e)
	id := job.ID
	var raw []byte
	err := e.invoke(ctx, job, job.dispatch.route(false).writer, func(Models) (agent.Usage, error) {
		raw = callSnapshot(t, e)
		rows, ok := e.AttemptViews(id)
		if !ok || len(rows) != 1 || rows[0].Calls != 0 {
			t.Fatal("pending call counted as settled")
		}
		requirePrivate(t, rows, "agent_calls", "calls_incomplete", "inflight_calls", "attempt_started_at")
		return agent.Usage{Input: 100}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := e.AttemptViews(id)
	if !ok || len(rows) != 1 || rows[0].CallsIncomplete || !slices.Equal(rows[0].AgentCalls, e.db.Tasks[0].Calls) || len(rows[0].AgentCalls) != 1 {
		t.Fatal("settled writer missing from active attempt")
	}
	// Boot from the same attempt before the reply arrived. Only the
	// recovery charge is visible, never the registration or later reply.
	x, _ := bootCallSnapshot(t, e, raw)
	before := digest(x.db)
	rows, ok = x.AttemptViews(id)
	if !ok || len(rows) != 1 || rows[0].Status != "interrupted" || rows[0].CallsIncomplete || len(rows[0].AgentCalls) != 1 {
		t.Fatal("missing interrupted attempt")
	}
	c := rows[0].AgentCalls[0]
	if !c.Estimated || c.Status != "failed" || c.Cost != rows[0].Cost || c.Cost == 0 || c.Duration != 0 || c.Usage != (agent.Usage{}) {
		t.Fatal("recovery estimate or usage changed")
	}
	requirePrivate(t, rows, "inflight_calls", "estimate_usd", "attempt_started_at", "journal_digest", "expected behavior")
	requirePrivate(t, x.db.History, "agent_calls", "calls_incomplete")
	rows[0].AgentCalls[0].Model = "mutated"
	if digest(x.db) != before {
		t.Fatal("projection changed private history or returned aliased data")
	}
}

func TestAttemptViewsRepeatedNumberAndScope(t *testing.T) {
	e, _ := liveHarness(t)
	job := e.db.Tasks[0]
	start := now().Add(-time.Hour)
	at := func(n int) time.Time { return start.Add(time.Duration(n) * time.Second) }
	const key = "opaque-model-key-rotated"
	e.SetProviderKeys(map[string]string{"old": key})
	job.Calls = []CallRecord{
		{Attempt: 1, Time: at(0), Name: "original", Stage: "code", Status: "failed"},
		{Attempt: 1, Time: at(3), Name: key, Stage: "review", Status: "failed", Model: "model-" + key, Provider: "token=private", Cost: .1},
		{Attempt: 1, Time: at(4), Name: key, Stage: "review", Status: "ok", Model: "backup", Fallback: true, Cost: .2},
		{Attempt: 2, Time: at(6), Name: "outside-policy", Stage: "code", Status: "ok"},
		{Attempt: 3, Time: at(8), Name: "hidden-role", Stage: "plan", Status: "failed"},
	}
	h := []AttemptRecord{
		{Attempt: 1, Started: at(0), Finished: at(1), Calls: 1, Status: "interrupted"},
		{Attempt: 1, Started: at(2), Finished: at(4), Calls: 2, Cost: .3, Status: "retry", Files: []string{"src/y"}, Review: key + "通过"},
		{Attempt: 2, Started: at(5), Finished: at(6), Calls: 1, Status: "failed", Files: []string{"other/z"}},
		{Attempt: 3, Started: at(7), Finished: at(8), Calls: 1, Status: "failed", Files: []string{"src/x"}, Diff: "+" + key},
		{Attempt: 4, Started: at(9), Finished: at(10), Status: "pr_open", Replay: true},
	}
	e.db.History = map[string][]AttemptRecord{job.ID: h}
	before := digest(e.db)
	rows, ok := e.AttemptViews(job.ID)
	if !ok || len(rows) != 4 || rows[0].CallsIncomplete || !rows[1].Hidden || !rows[1].CallsIncomplete ||
		len(rows[1].AgentCalls) != 0 || len(rows[2].AgentCalls) != 2 || len(rows[3].AgentCalls) != 1 {
		t.Fatal("reused number or private attempt changed the call boundaries")
	}
	requirePrivate(t, rows[0], "agent_calls", "calls_incomplete")
	requirePrivate(t, rows, key, "token=private", "outside-policy", "other/z", "hidden-role")
	first, second := rows[2].AgentCalls[0], rows[2].AgentCalls[1]
	if first.Name != privateText || first.Model != privateText || first.Provider != privateText || first.Cost != .1 ||
		second.Name != privateText || second.Model != "backup" || !second.Fallback || rows[3].AgentCalls[0].Name != "original" {
		t.Fatal("role labels, fallback or invocation order incorrect")
	}
	if digest(e.db) != before {
		t.Fatal("view mutated historical data")
	}
	job.Files = []string{"other/z"}
	if rows, ok := e.AttemptViews(job.ID); !ok || len(rows) != 0 {
		t.Fatal("hidden task has visible history")
	}
}

func TestAttemptViewsClippedParallelCalls(t *testing.T) {
	e, _ := liveHarness(t)
	job := e.db.Tasks[0]
	for i := 1; i <= 8; i++ {
		job.Attempt, job.Updated = i, now().Add(time.Duration(i-9)*time.Minute)
		e.beginAttempt(job)
		for j := 0; j < 14; j++ {
			// Simulate interleaved primary and backup settlement. A response
			// recovered after a parallel sibling can carry an earlier time.
			offset := j + 1
			if j >= 7 {
				offset = 21 - j
			}
			c := CallRecord{Attempt: i, Time: job.Updated.Add(time.Duration(offset) * time.Second),
				Name: string(rune('A' + j%7)), Stage: "review", Status: "failed", Cost: .01, Fallback: j >= 7}
			e.appendCall(job, c)
		}
		a := e.openAttempt(job.ID)
		a.Status, a.Finished = "interrupted", job.Updated.Add(20*time.Second)
	}
	rows, ok := e.AttemptViews(job.ID)
	if !ok || len(rows) != 8 || len(job.Calls) != 100 || len(rows[7].AgentCalls) != 0 || !rows[7].CallsIncomplete || rows[7].Calls != 14 {
		t.Fatal("oldest batch must retain its summary only")
	}
	for i, row := range rows[:7] {
		end := len(job.Calls) - i*14
		if row.CallsIncomplete || !slices.Equal(row.AgentCalls, job.Calls[end-14:end]) {
			t.Fatalf("wrong settlement order for batch %d", i)
		}
	}
}

func TestAttemptViewsUnverifiedBoundary(t *testing.T) {
	e, _ := liveHarness(t)
	job := e.db.Tasks[0]
	start := now().Add(-time.Minute)
	for i := 0; i < 3; i++ {
		job.Attempt, job.Updated = i+1, start.Add(time.Duration(i)*time.Second)
		e.beginAttempt(job)
		e.appendCall(job, CallRecord{Attempt: i + 1, Time: job.Updated, Stage: "plan", Name: "planner", Status: "ok", Cost: .01})
		a := e.openAttempt(job.ID)
		a.Status, a.Finished = "retry", job.Updated.Add(time.Millisecond)
	}
	original := slices.Clone(job.Calls)
	for name, mutate := range map[string]func(*CallRecord){
		"attempt":   func(c *CallRecord) { c.Attempt++ },
		"before":    func(c *CallRecord) { c.Time = c.Time.Add(-time.Millisecond) },
		"after":     func(c *CallRecord) { c.Time = c.Time.Add(time.Second) },
		"cost":      func(c *CallRecord) { c.Cost++ },
		"unsettled": func(c *CallRecord) { c.Status = "running" },
		"foreign":   func(c *CallRecord) { c.Stage = "goal" },
	} {
		t.Run(name, func(t *testing.T) {
			job.Calls = slices.Clone(original)
			mutate(&job.Calls[1])
			rows, ok := e.AttemptViews(job.ID)
			if !ok || len(rows) != 3 || len(rows[0].AgentCalls) != 1 || rows[0].CallsIncomplete {
				t.Fatal("newest complete attempt missing")
			}
			for _, row := range rows[1:] {
				if !row.CallsIncomplete || len(row.AgentCalls) != 0 || row.Cost != .01 {
					t.Fatal("unverified boundary exposed details or damaged the summary")
				}
			}
		})
	}
}
