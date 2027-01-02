package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"forgepilot/internal/agent"
)

func TestTokenHistoryCostSum(t *testing.T) {
	for _, tc := range []struct {
		inputPrice, outputPrice float64
		output                  int
		fee, micros             float64
	}{
		{4.5, 12, 1583, .1000005, 90300452},
		{3.5, 20, 1927, .1015435, 91693781},
	} {
		u := agent.Usage{Input: 18001, Output: tc.output}
		r := role{profile: agent.Profile{InputPrice: tc.inputPrice, OutputPrice: tc.outputPrice}}
		call := CallRecord{Time: now().UTC().AddDate(0, 0, 1), Status: "ok", Usage: u, Cost: r.cost(u)}
		if call.Cost != tc.fee {
			t.Fatal(call.Cost)
		}
		for _, repos := range []int{1, 2} {
			for _, retired := range []int{0, 100} {
				t.Run(fmt.Sprintf("%.7f/%d-repos/%d-retired", tc.fee, repos, retired), func(t *testing.T) {
					checkTokenHistoryCostSum(t, call, tc.micros, repos, retired)
				})
			}
		}
	}
}

func checkTokenHistoryCostSum(t *testing.T, call CallRecord, micros float64, repos, retired int) {
	t.Helper()
	e, _ := liveHarness(t)
	e.dayAt(call.Time)
	e.db.Tasks = nil
	// Interleave the two repositories to get 450 and 453 charges.
	for i := range 301 {
		repo := "demo/checkout"
		if repos == 2 && i%2 == 0 {
			repo = "demo/payments"
		}
		if i < retired {
			for range 3 {
				e.db.archiveCall(repo, "task", call, false)
			}
			continue
		}
		e.db.Tasks = append(e.db.Tasks, &Task{Repo: repo, Cost: 3 * call.Cost, Calls: []CallRecord{call, call, call}})
	}
	h := readTokenHistory(t, e, AdminEntry())
	if h.Partial || len(h.Rows) != repos {
		t.Fatal(h)
	}
	var total float64
	for i, row := range h.Rows {
		n := 903
		if repos == 2 {
			n = 450 + 3*i
		}
		want := float64(n) * call.Cost
		if row.Calls != n || row.Archived != 3*retired/repos || row.Input != n*call.Usage.Input || row.Output != n*call.Usage.Output ||
			math.Abs(row.Cost-want) > math.Nextafter(want, math.Inf(1))-want {
			t.Errorf("bucket: %+v, want %d calls costing %.17g", row, n, want)
		}
		total += row.Cost
	}
	v, err := e.TokenMonthView(AdminEntry(), "")
	var month tokenMonth
	if err != nil || json.Unmarshal(v.Body, &month) != nil || month.Partial || month.Calls != 903 ||
		month.Archived != int64(retired*3) || month.Cost != total {
		t.Fatalf("month: %+v, history %.17g, error %v", month, total, err)
	}
	// The exact decimal sum is a half-microdollar tie. Allow
	// one binary step of representation noise at that boundary.
	if math.Round(math.Nextafter(total*1e6, math.Inf(1))) != micros {
		t.Errorf("total %.17g, want %.0f microdollars", total, micros)
	}
}

func TestTokenArchiveCostSumRestart(t *testing.T) {
	e, _ := liveHarness(t)
	at := now().UTC().AddDate(0, 0, 1)
	e.dayAt(at)
	job := e.db.Tasks[0]
	call := CallRecord{Time: at, Stage: "code", Status: "ok", Usage: agent.Usage{Input: 18001, Output: 1583}, Cost: .1000005}
	for range 902 {
		e.db.archiveCall(job.Repo, "task", call, false)
	}
	e.appendCall(job, call)
	archive := e.db.TokenArchive
	prior := archive.Rows[0]
	if prior.Cost != 902*call.Cost {
		t.Errorf("retired charges %.17g, want %.17g", prior.Cost, 902*call.Cost)
	}
	// Preparing a replacement or rejecting an invalid receipt must not
	// mutate the original archive, including its in-memory accumulator.
	pending := archive.clone()
	if !pending.Rows[0].add(call, false) || pending.Rows[0].Cost != 903*call.Cost || archive.Rows[0] != prior {
		t.Fatal("rollback changed the original bucket")
	}
	saturated := prior
	saturated.Input = maxTokenCounter - saturated.Output
	if before := saturated; saturated.add(call, false) || saturated != before {
		t.Fatal("rejected receipt changed the accumulator")
	}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	raw := callSnapshot(t, e)
	if bytes.Contains(raw, []byte(`"charges"`)) || CheckTokenArchive("live", bytes.NewReader(raw)) != nil {
		t.Fatal("unexpected persistent archive format")
	}
	// At 902 calls the unpublished correction would move the next
	// charge by one ULP. A reader must use the same base on either
	// side of a restart, including for an old cost-only archive.
	restarted, _ := bootCallSnapshot(t, e, raw)
	legacy := readCallState(t, raw)
	legacy.TokenArchive.Rows[0].Coverage = tokenCoverage{}
	older, _ := bootCallSnapshot(t, e, encodeCallState(t, legacy))
	for _, engine := range []*Engine{e, restarted, older} {
		h := readTokenHistory(t, engine, AdminEntry())
		if h.Partial || len(h.Rows) != 1 || h.Rows[0].Archived != 902 || h.Rows[0].Calls != 903 ||
			h.Rows[0].Cost != prior.Cost+call.Cost || h.Rows[0].ArchivedUsage["cost_usd"] != prior.Cost {
			t.Fatalf("inconsistent archive base: %+v", h)
		}
	}
	for _, engine := range []*Engine{restarted, older} {
		engine.db.archiveCall(job.Repo, "task", call, false)
		if got := engine.db.TokenArchive.Rows[0].Cost; got != prior.Cost+call.Cost {
			t.Fatalf("lost persisted cost after restart: %.17g", got)
		}
	}
}

func TestTokenHistoryCostSumValidators(t *testing.T) {
	e, _ := liveHarness(t)
	a := AdminEntry()
	e.dayAt(now().UTC().AddDate(0, 0, 1))
	tag := a.ViewTag(e.revisionPulse.tag)
	for _, tc := range []struct {
		prefix, salt string
		read         func(AccessEntry, string) (TaskView, error)
	}{
		{`"tokens.`, "token-history-v3", e.TokenHistoryView},
		{`"token_month.`, "token-month-v1", e.TokenMonthView},
	} {
		old := tc.prefix + digest([]any{tc.salt, tag, a.ID, a.sessionID, a.Role, a.Scope, a.Repositories, e.db.Day}) + `"`
		v, err := tc.read(a, old)
		if err != nil || v.ETag == old || v.Body == nil || v.StateTag != tag {
			t.Fatalf("reused uncompensated totals for %s: %v", tc.salt, err)
		}
		if cached, err := tc.read(a, v.ETag); err != nil || cached.Body != nil {
			t.Fatalf("fresh totals could not be revalidated: %v", err)
		}
	}
}
