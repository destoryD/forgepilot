package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

type historySample struct {
	View, Mode, Day, From string
	Planning, Partial     bool
	Rows                  []struct {
		Day, Repo, Kind                                                         string
		Calls, Missing, Estimated, Failed, Archived, Input, Output, Read, Write int
		Cost                                                                    float64                         `json:"cost_usd"`
		ArchivedUsage                                                           map[string]any                  `json:"archived_usage"`
		Coverage                                                                struct{ Known, Reported int64 } `json:"cache_coverage"`
	}
}

func readTokenHistory(t *testing.T, e *Engine, a AccessEntry) historySample {
	t.Helper()
	view, err := e.TokenHistoryView(a, "")
	var report historySample
	if err != nil || json.Unmarshal(view.Body, &report) != nil || report.View != "token_history" || report.Day != e.db.Day || report.From != tokenStart(report.Day) || report.Rows == nil {
		t.Fatalf("bad history: %s %v", view.Body, err)
	}
	for _, s := range []string{"brief", "request_digest", "goal_plans", "private", "token_archive", "agent_calls", "model", "key_digest", "steps", "idempotency_key"} {
		if bytes.Contains(view.Body, []byte(s)) {
			t.Fatal("detail in history", s)
		}
	}
	return report
}

func TestTokenArchiveEvictionRestartAndRollback(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	dir := t.TempDir()
	e := openPlanning(t, dir, f)
	// Keep the single-day totals stable even when the test spans UTC midnight.
	e.dayAt(now().AddDate(0, 0, 1))
	const repo = "test/project"
	if err := e.Create(repo, "private work", ""); err != nil {
		t.Fatal(err)
	}
	item := e.db.Tasks[0]
	rec := CallRecord{Stage: "code", Name: "private", Provider: "private", Model: "private", Status: "ok", Attempt: 1,
		Usage: agent.Usage{Input: 6, Output: 2, CacheRead: 2, CacheWrite: 1}, Cost: .01}
	// Exercise the real daily counters and persistent replacement, including
	// one estimated failure that is no longer in the per-task tail.
	for i := 0; i < 107; i++ {
		c := rec
		if i == 2 {
			c.Status = "failed"
			c.Usage = agent.Usage{}
			c.Estimated = true
		}
		if err := e.recordCall(item.ID, c, 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(item.Calls) != 100 || len(e.db.TokenArchive.Rows) != 1 {
		t.Fatal("lost detailed task tail")
	}
	for i := 0; i < 67; i++ {
		req := planningRequest(t, e)
		req.Key = fmt.Sprintf("retained-history-key-%03d", i)
		if got, err := e.DecomposeGoal(t.Context(), req); err != nil || got.Replayed {
			t.Fatal(i, err)
		}
		if i == 66 {
			if got, err := e.DecomposeGoal(t.Context(), req); err != nil || !got.Replayed {
				t.Fatal("could not replay", err)
			}
		}
	}
	check := func() {
		t.Helper()
		if len(e.db.Plans) != 64 || f.requests.Load() != 67 || len(e.db.TokenArchive.Rows) != 2 {
			t.Fatal("duplicate billing")
		}
		before := digest(e.db)
		r := readTokenHistory(t, e, AdminEntry())
		if r.Partial || !r.Planning || len(r.Rows) != 2 {
			t.Fatalf("%+v", r)
		}
		p, w := r.Rows[0], r.Rows[1]
		for i, b := range e.db.TokenArchive.Rows {
			want := map[string]any{"input": float64(b.Input), "output": float64(b.Output), "cost_usd": b.Cost}
			if !maps.Equal(r.Rows[i].ArchivedUsage, want) {
				t.Fatalf("lost %s archive across eviction or restart: %+v", b.Kind, r.Rows[i].ArchivedUsage)
			}
		}
		if p.Coverage.Known != 67 || p.Coverage.Reported != 67 || w.Coverage.Known != 106 || w.Coverage.Reported != 106 {
			t.Fatalf("coverage lost across retention boundary: %+v %+v", p.Coverage, w.Coverage)
		}
		if p.Kind != "planning" || p.Calls != 67 || p.Archived != 3 || p.Input != 67*200 || p.Output != 67*80 ||
			p.Read != 67*50 || p.Write != 67*25 || p.Estimated+p.Failed+p.Missing != 0 || math.Abs(p.Cost-67*.00036) > 1e-12 {
			t.Fatalf("planning totals: %+v", p)
		}
		if w.Kind != "task" || w.Calls != 107 || w.Archived != 7 || w.Input != 106*6 || w.Output != 106*2 || w.Read != 106*2 ||
			w.Write != 106 || w.Missing != 1 || w.Failed != 1 || w.Estimated != 1 || math.Abs(w.Cost-1.07) > 1e-12 ||
			math.Abs(p.Cost+w.Cost-e.db.Spent) > 1e-12 {
			t.Fatalf("task totals: %+v", w)
		}
		for _, kind := range []string{"full", "summary", "report"} {
			view, err := e.StateView(AdminEntry(), kind, "")
			if err != nil || bytes.Contains(view.Body, []byte("token_archive")) {
				t.Fatal("exposed persisted archive", kind, err)
			}
		}
		if digest(e.db) != before {
			t.Fatal("reading history mutated the ledger")
		}
	}
	check()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = openPlanning(t, dir, f)
	check()
	raw, err := os.ReadFile(e.path)
	if err != nil || CheckTokenArchive("live", bytes.NewReader(raw)) != nil {
		t.Fatal("invalid saved archive", err)
	}
	req := planningRequest(t, e)
	req.Key = "retained-history-plan-lost"
	archive, plans := digest(e.db.TokenArchive), digest(e.db.Plans)
	e.path = t.TempDir()
	if _, err := e.DecomposeGoal(t.Context(), req); err == nil || e.fault == nil || f.requests.Load() != 67 ||
		digest(e.db.TokenArchive) != archive || digest(e.db.Plans) != plans {
		t.Fatal("failed save retired another receipt", err)
	}
}

func TestTokenHistoryArchivedUsagePrecision(t *testing.T) {
	e, _ := liveHarness(t)
	job := e.db.Tasks[0]
	at := now().UTC().AddDate(0, 0, 1)
	e.dayAt(at)
	// A missing receipt with a genuine zero charge still has an archive
	// entry. Today's tiny amount disappears if recovered by subtraction.
	e.db.archiveCall(job.Repo, "task", CallRecord{Time: at.AddDate(0, 0, -1), Status: "failed"}, false)
	const tiny = 1e-20
	e.db.archiveCall(job.Repo, "task", CallRecord{Time: at, Status: "ok", Usage: agent.Usage{Input: 2, Output: 1}, Cost: tiny}, false)
	if err := e.recordCall(job.ID, CallRecord{Stage: "code", Status: "ok", Usage: agent.Usage{Input: 3, Output: 4}, Cost: .125}, 0); err != nil {
		t.Fatal(err)
	}
	before := digest(e.db)
	a := AdminEntry()
	tag := a.ViewTag(e.revisionPulse.tag)
	legacy := `"tokens.` + digest([]any{"token-history", tag, a.ID, a.sessionID, a.Role, a.Scope, a.Repositories, e.db.Day}) + `"`
	view, err := e.TokenHistoryView(a, legacy)
	if err != nil || view.Body == nil || view.ETag == legacy || view.StateTag != tag {
		t.Fatal("stale history validator survived the response format change", err)
	}
	h := readTokenHistory(t, e, a)
	if h.Partial || len(h.Rows) != 2 {
		t.Fatalf("unexpected history: %+v", h)
	}
	zero, mixed := h.Rows[0], h.Rows[1]
	if zero.Calls != 1 || zero.Archived != 1 || zero.Missing != 1 ||
		!maps.Equal(zero.ArchivedUsage, map[string]any{"input": 0.0, "output": 0.0, "cost_usd": 0.0}) {
		t.Fatalf("missing explicit zeroes: %+v", zero)
	}
	if mixed.Calls != 2 || mixed.Archived != 1 || mixed.Input != 5 || mixed.Output != 5 || mixed.Cost != .125 ||
		!maps.Equal(mixed.ArchivedUsage, map[string]any{"input": 2.0, "output": 1.0, "cost_usd": tiny}) {
		t.Fatalf("archive usage was rounded or overwritten: %+v", mixed)
	}
	if digest(e.db) != before {
		t.Fatal("reading archive usage changed the ledger")
	}
}

func TestTokenArchiveConcurrentSettlementAndRevocation(t *testing.T) {
	e := openPlanning(t, t.TempDir(), &planFixture{recorder: &recorder{}})
	const repo = "test/project"
	if err := e.Create(repo, "private work", ""); err != nil {
		t.Fatal(err)
	}
	_, actor, err := e.MintForRepos("analyst", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	rec := CallRecord{Stage: "code", Name: "private", Provider: "private", Model: "private", Status: "ok", Attempt: 1,
		Usage: agent.Usage{Input: 3, Output: 1}, Cost: .001}
	id := e.db.Tasks[0].ID
	// Include both private planning and a different repository in the archive.
	rec.Time = now()
	e.db.archiveCall(repo, "planning", rec, false)
	e.db.archiveCall("other/project", "task", rec, false)
	e.db.TokenArchive.IncompleteThrough = e.db.Day
	visible := readTokenHistory(t, e, actor)
	if visible.Partial || len(visible.Rows) != 0 || !readTokenHistory(t, e, AdminEntry()).Partial {
		t.Fatal("unrelated gaps must not affect short, unarchived task histories")
	}
	e.db.TokenArchive.IncompleteThrough = ""
	for range taskCallLimit {
		if err := e.recordCall(id, rec, 0); err != nil {
			t.Fatal(err)
		}
	}
	const more = 24
	writes := make(chan error, more)
	go func() {
		defer close(writes)
		for range more {
			writes <- e.recordCall(id, rec, 0)
		}
	}()
	// Each read must see a single snapshot on either side of an eviction.
	prior := taskCallLimit
	var tag string
	var failure string
	for err := range writes {
		if err != nil {
			failure = err.Error()
			continue
		}
		view, err := e.TokenHistoryView(actor, "")
		var h historySample
		if err != nil || json.Unmarshal(view.Body, &h) != nil || h.Planning || h.Partial || len(h.Rows) != 1 {
			failure = "invalid scoped history"
			continue
		}
		row := h.Rows[0]
		if row.Repo != repo || row.Kind != "task" || row.Calls < prior || row.Archived != row.Calls-taskCallLimit ||
			row.Coverage.Known != int64(row.Calls) || row.Coverage.Reported != 0 ||
			row.Input != 3*row.Calls || row.Output != row.Calls || math.Abs(row.Cost-.001*float64(row.Calls)) > 1e-12 {
			failure = "torn or unscoped history"
		}
		prior, tag = row.Calls, view.ETag
	}
	if failure != "" || prior != taskCallLimit+more || tag == "" {
		t.Fatal(failure, prior)
	}
	if err := e.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	if view, err := e.TokenHistoryView(actor, tag); !errors.Is(err, ErrAccountCredentials) || view.ETag != "" || view.Body != nil {
		t.Fatal("revocation must precede conditional reads", err)
	}
}

func TestTokenArchiveDaysAndLimits(t *testing.T) {
	const day = "2028-03-01"
	at, _ := time.Parse(time.DateOnly, day)
	c := CallRecord{Time: at, Status: "ok", Usage: agent.Usage{Input: 2, Output: 1}, Cost: .2}
	s := State{Mode: "live", Schema: 10, Day: day}
	const repo = "example/shop"
	for n := 0; n <= 366; n++ {
		c.Time = at.AddDate(0, 0, -n)
		s.archiveCall(repo, "task", c, false)
	}
	rows := s.TokenArchive.Rows
	if len(rows) != 366 || rows[0].Day != "2027-03-02" || rows[len(rows)-2].Day != "2028-02-29" ||
		s.validateTokenArchive() != nil {
		t.Fatal("UTC leap year boundaries", len(rows), rows[0])
	}
	s.Day = "2029-03-02"
	s.trimTokenArchive()
	if s.TokenArchive != nil {
		t.Fatal("expired archive retained")
	}
	s.Day = day
	c.Time = at.AddDate(0, 0, -1)
	for i := range tokenBucketLimit {
		s.archiveCall(fmt.Sprintf("repo/p%05d", i), "task", c, false)
	}
	c.Time = at
	s.archiveCall(repo, "planning", c, true)
	s.archiveCall(repo, "planning", c, false)
	c.Time = at.AddDate(0, 0, -12)
	s.archiveCall(repo, "task", c, false)
	rows = s.TokenArchive.Rows
	if s.validateTokenArchive() != nil || len(rows) != tokenBucketLimit || s.TokenArchive.IncompleteThrough != "2028-02-29" ||
		rows[0].Repo != "repo/p00001" || rows[len(rows)-1].Calls != 2 || rows[len(rows)-1].Estimated != 1 {
		t.Fatal("archive cap lost recent usage")
	}
	s.Day = "2029-03-01"
	s.trimTokenArchive()
	if len(s.TokenArchive.Rows) != 1 || s.TokenArchive.IncompleteThrough != "" {
		t.Fatal("truncation warning should expire")
	}
}

func TestTokenArchiveFullTailRestart(t *testing.T) {
	for _, kind := range []string{"task", "planning"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			f := &planFixture{recorder: &recorder{}}
			e := openPlanning(t, dir, f)
			if kind == "task" {
				if err := e.Create("test/project", "work", ""); err != nil {
					t.Fatal(err)
				}
				for range taskCallLimit {
					e.appendCall(e.db.Tasks[0], CallRecord{Time: now(), Attempt: 1, Stage: "code", Name: "writer", Model: "test", Provider: "default", Status: "ok", Usage: agent.Usage{Input: 1}})
				}
				if err := e.save(); err != nil {
					t.Fatal(err)
				}
			} else {
				for i := range planHistoryLimit {
					req := planningRequest(t, e)
					req.Key = fmt.Sprintf("full-tail-restart-%03d", i)
					if _, err := e.DecomposeGoal(t.Context(), req); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 2 {
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e = openPlanning(t, dir, f)
				got := readTokenHistory(t, e, AdminEntry())
				if got.Partial || len(got.Rows) != 1 || got.Rows[0].Archived != 0 || got.Rows[0].Kind != kind {
					t.Fatal("exact capacity is not truncation", got)
				}
			}
			s := &e.db
			s.TokenArchive = nil // a legacy file with no archive marker
			last := s.Day
			at, _ := time.Parse(time.DateOnly, last)
			s.Day = at.AddDate(0, 0, 3).Format(time.DateOnly)
			s.openTokenArchive()
			if s.TokenArchive == nil || s.TokenArchive.IncompleteThrough != last {
				t.Fatal("legacy gap should end with the last possible call")
			}
			s.Day = at.AddDate(0, 0, tokenHistoryDays).Format(time.DateOnly)
			for range 2 {
				s.trimTokenArchive()
				s.openTokenArchive()
				if s.TokenArchive != nil {
					t.Fatal("reopened an expired gap", s.TokenArchive)
				}
			}
		})
	}
}

func TestTokenHistoryUnorderedUTCBoundaries(t *testing.T) {
	midnight := time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC)
	h := tokenHistory{Day: "2028-03-01", From: tokenStart("2028-03-01"), Planning: true}
	first, err := time.Parse(time.DateOnly, h.From)
	if err != nil {
		t.Fatal(err)
	}
	call := func(at time.Time, input int) CallRecord {
		return CallRecord{Time: at, Status: "ok", Usage: agent.Usage{Input: input}}
	}
	west, east := time.FixedZone("west", -7*3600), time.FixedZone("east", 8*3600)
	last := midnight.Add(24*time.Hour - time.Nanosecond)
	leap := midnight.Add(-time.Nanosecond)
	tasks := []taskUsageTail{
		{repo: "a/b", calls: []CallRecord{call(midnight.In(west), 1), call(last.In(east), 2), call(leap.In(east), 4)}},
		{repo: "x/y", calls: []CallRecord{call(leap, 8), call(first.Add(-time.Nanosecond), 16), call(first.In(west), 32)}},
		{repo: "a/b", calls: []CallRecord{call(midnight, 64), call(midnight.In(east), 128)}},
	}
	plans := []PlanRecord{{Repo: "a/b", Call: call(midnight, 256), Estimated: true}}
	h.merge(tasks, plans)
	if h.Partial || len(h.Rows) != 5 {
		t.Fatalf("unexpected coverage: %+v", h)
	}
	var got []string
	for _, r := range h.Rows {
		got = append(got, fmt.Sprintf("%s %s %s %d %d %d", r.Day, r.Repo, r.Kind, r.Calls, r.Input, r.Estimated))
	}
	want := []string{h.From + " x/y task 1 32 0", "2028-02-29 a/b task 1 4 0", "2028-02-29 x/y task 1 8 0",
		"2028-03-01 a/b planning 1 256 1", "2028-03-01 a/b task 4 195 0"}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected UTC grouping: %v", got)
	}
}

func TestTokenArchiveLegacyAndUncertainCalls(t *testing.T) {
	at, _ := time.Parse(time.DateOnly, "2028-01-02")
	s := State{Mode: "live", Schema: 10, Day: "2028-01-02", Plans: make([]planReceipt, 64)}
	s.openTokenArchive()
	if s.TokenArchive == nil || s.TokenArchive.IncompleteThrough != s.Day || s.validateTokenArchive() != nil {
		t.Fatal("legacy coverage was overstated")
	}
	r := tokenHistory{Day: s.Day, From: tokenStart(s.Day), Planning: true}
	good := CallRecord{Time: at.Add(-time.Hour), Usage: agent.Usage{Input: 99, Output: 1}, Status: "ok"}
	r.merge([]taskUsageTail{{repo: "a/b", calls: []CallRecord{good, {Status: "simulated", Time: at}, {Time: at.Add(time.Hour * 25), Status: "ok"}, {}}}},
		[]PlanRecord{{Repo: "a/b", Estimated: true, Call: CallRecord{Time: at, Status: "interrupted", Cost: .9}}})
	if !r.Partial || len(r.Rows) != 2 || r.Rows[0].Input != 99 || r.Rows[0].Day != "2028-01-01" || r.Rows[1].Missing != 1 ||
		r.Rows[1].Cost != .9 || r.Rows[1].Estimated != 1 || r.Rows[1].Failed != 1 {
		t.Fatalf("%+v", r)
	}
	c := CallRecord{Time: at, Status: "failed", Cost: 1, Estimated: true}
	s.archiveCall("a/b", "task", c, false)
	original := s.TokenArchive.clone()
	s.archiveCall("a/b", "task", c, false)
	if slices.Equal(s.TokenArchive.Rows, original.Rows) || original.Rows[0].Calls != 1 {
		t.Fatal("prior snapshot mutated")
	}
}

func TestTokenArchivePlanAcrossMidnight(t *testing.T) {
	f := &planFixture{recorder: &recorder{}}
	dir := t.TempDir()
	e := openPlanning(t, dir, f)
	first := now().UTC().AddDate(0, 0, 1)
	second := first.AddDate(0, 0, 1)
	e.dayAt(first)
	req := planningRequest(t, e)
	for i := range 64 {
		req.Key = fmt.Sprintf("midnight-plan-key-%03d", i)
		if got, err := e.DecomposeGoal(t.Context(), req); err != nil || got.Replayed {
			t.Fatal(i, err)
		}
	}
	next := planningRequest(t, e)
	next.Key = "midnight-plan-key-064"
	e.dayAt(second)
	if got, err := e.DecomposeGoal(t.Context(), req); err != nil || !got.Replayed {
		t.Fatal("yesterday's receipt must remain replayable", err)
	}
	if _, err := e.DecomposeGoal(t.Context(), next); err == nil || !strings.Contains(err.Error(), "重新预览") ||
		f.requests.Load() != 64 || e.db.Spent != 0 {
		t.Fatal("stale quote charged or admitted", err, e.db.Spent, f.requests.Load())
	}
	next.Revision = planningRequest(t, e).Revision
	if got, err := e.DecomposeGoal(t.Context(), next); err != nil || got.Replayed {
		t.Fatal("fresh quote failed", err)
	}
	check := func() {
		t.Helper()
		for _, past := range []PlanRequest{req, next} {
			if got, err := e.DecomposeGoal(t.Context(), past); err != nil || !got.Replayed {
				t.Fatal("retained request was not replayed", err)
			}
		}
		r := readTokenHistory(t, e, AdminEntry())
		if r.Partial || len(r.Rows) != 2 || f.requests.Load() != 65 || math.Abs(e.db.Spent-.00036) > 1e-12 {
			t.Fatalf("unexpected totals: %+v, calls=%d spent=%g", r, f.requests.Load(), e.db.Spent)
		}
		for i, day := range []time.Time{first, second} {
			row := r.Rows[i]
			n := []int{64, 1}[i]
			if row.Day != day.Format(time.DateOnly) || row.Kind != "planning" || row.Calls != n ||
				row.Archived != 1-i || row.Input != n*200 || row.Output != n*80 ||
				row.Read != n*50 || row.Write != n*25 || row.Coverage.Known != int64(n) ||
				row.Coverage.Reported != int64(n) || math.Abs(row.Cost-float64(n)*.00036) > 1e-12 {
				t.Fatalf("incorrect daily bucket: %+v", row)
			}
		}
	}
	check()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = openPlanning(t, dir, f)
	check()
}

func TestTokenArchiveMixedCoverageSameDay(t *testing.T) {
	const repo = "demo/checkout"
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	old := tokenBucket{Day: at.Format(time.DateOnly), Repo: repo, Kind: "task", Calls: 4, Missing: 1, Input: 20, Output: 5, Read: 5}
	s := State{Mode: "live", Day: old.Day, TokenArchive: &tokenArchive{Rows: []tokenBucket{old}}}
	before := s.TokenArchive.clone()
	add := func(u agent.Usage) {
		s.archiveCall(repo, "task", CallRecord{Time: at, Status: "ok", Usage: u}, false)
	}
	var zero agent.Usage
	if err := json.Unmarshal([]byte(`{"prompt_tokens":8,"cache_read_tokens":0}`), &zero); err != nil {
		t.Fatal(err)
	}
	add(agent.Usage{})
	if raw, err := json.Marshal(s.TokenArchive); err != nil || bytes.Contains(raw, []byte("cache_coverage")) {
		t.Fatalf("missing usage must preserve the old format: %s, %v", raw, err)
	}
	add(zero)
	add(agent.Usage{Input: 2, CacheWrite: 3})
	add(agent.Usage{Output: 6})
	want := old
	want.Calls, want.Missing, want.Input, want.Output = 8, 2, 30, 11
	want.Coverage = tokenCoverage{Known: 3, Reported: 1}
	if before.Rows[0] != old || !slices.Equal(s.TokenArchive.Rows, []tokenBucket{want}) {
		t.Fatalf("incorrect merge or modified rollback copy: %+v, %+v", s.TokenArchive, before)
	}
	raw, err := json.Marshal(s.TokenArchive)
	if err != nil {
		t.Fatal(err)
	}
	var after tokenArchive
	if err := json.Unmarshal(raw, &after); err != nil || !slices.Equal(after.Rows, []tokenBucket{want}) {
		t.Fatalf("mixed coverage did not survive reload: %s, %v", raw, err)
	}
}

func TestTokenArchiveCoverageInput(t *testing.T) {
	const state = `{"mode":"live","schema_version":10,"day":"2028-03-01","tasks":[],"token_archive":{"rows":[{"day":"2028-02-29","repo":"demo/checkout","kind":"task","calls":4,"input":2,"output":4,"read":1,"write":1,"missing":1,"failed":0,"estimated":1,"cost_usd":0.25`
	const tail = `}]}}`
	const key = `,"cache_coverage":`
	// An old aggregate can contain cache tokens without knowing how many
	// calls reported them. Appending an unreported call is valid.
	for _, extra := range []string{"", key + `{"known":1,"reported":0}`, key + `{"known":3,"reported":2}`} {
		raw := state + extra + tail
		if CheckTokenArchive("live", strings.NewReader(raw)) != nil || CheckState("live", strings.NewReader(raw)) != nil {
			t.Fatalf("rejected compatible coverage %s", extra)
		}
	}
	for _, bad := range []string{
		`null`, `[]`, `{}`, `{"known":1}`, `{"reported":0}`, `{"known":0,"reported":0}`,
		`{"known":null,"reported":0}`, `{"known":2,"reported":null}`, `{"known":true,"reported":1}`,
		`{"known":1.0,"reported":1}`, `{"known":1,"reported":-1}`, `{"known":2,"reported":"1"}`,
		`{"known":2,"reported":0,"unknown":1}`, `{"known":1,"reported":1,"reported":1}`,
		`{"Known":1,"reported":1}`, `{"known":4,"reported":2}`, `{"known":2,"reported":3}`,
		`{"known":3,"reported":3}`, `{"known":3,"reported":0}`,
	} {
		raw := state + key + bad + tail
		if CheckTokenArchive("live", strings.NewReader(raw)) == nil || CheckState("live", strings.NewReader(raw)) == nil {
			t.Fatalf("accepted invalid coverage %s", bad)
		}
	}
}

func TestTokenArchiveStrictInput(t *testing.T) {
	const row = `{"day":"2028-02-29","repo":"demo/checkout","kind":"task","calls":2,"input":3,"output":1,"read":1,"write":2,"missing":0,"failed":0,"estimated":1,"cost_usd":0.25}`
	const raw = `{"mode":"live","schema_version":10,"day":"2028-03-01","tasks":[],"token_archive":{"rows":[` + row + `]}}`
	if err := CheckState("live", strings.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{row, row + "," + row}, {row, "null"}, {row, "{}"}, {"2028-02-29", "2027-02-29"}, {"2028-02-29", "2028-03-02"},
		{`"kind":"task"`, `"kind":"review"`}, {`"repo":"demo/checkout"`, `"repo":"other"`},
		{`"read":1`, `"read":2`}, {`"missing":0`, `"missing":2`}, {`"estimated":1`, `"estimated":3`},
		{`"cost_usd":0.25`, `"cost_usd":1e-500`}, {`"failed":0,`, ""}, {`"write":2`, `"write":null`},
		{`"read":1`, `"read":1,"READ":1`}, {`"input":3`, `"input":9007199254740991`},
		{`"calls":2`, `"calls":5`}, {`"kind"`, `"title":"untrusted","kind"`},
		{`"rows"`, `"incomplete_through":"","rows"`}, {`"rows"`, `"unknown":false,"rows"`},
		{`"rows"`, `"incomplete_through":"2028-03-02","rows"`},
	} {
		altered := strings.Replace(raw, pair[0], pair[1], 1)
		if altered == raw || CheckState("live", strings.NewReader(altered)) == nil {
			t.Fatalf("accepted invalid archive change %q", pair)
		}
	}
}
