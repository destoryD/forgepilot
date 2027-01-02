package pilot

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func BenchmarkTokenHistory(b *testing.B) {
	b.Run("same-day", func(b *testing.B) { benchmarkTokenHistory(b, 1) })
	b.Run("100-days", func(b *testing.B) { benchmarkTokenHistory(b, 100) })
}

func benchmarkTokenHistory(b *testing.B, days int) {
	const repos, tasks, perTask = 100, 10_000, 10
	const charge = 0.002
	usage := agent.Usage{Input: 1500, Output: 250, CacheRead: 500, CacheWrite: 100}
	roles := [...]struct{ stage, name string }{
		{"plan", "规划"}, {"plan", "分析"}, {"code", "主 Agent"}, {"review", "审查"}, {"review", "复核"},
	}
	// Use complete UTC days so even the last call is in the past.
	first := now().Truncate(24*time.Hour).AddDate(0, 0, -days)
	var names [repos]string
	for i := range names {
		names[i] = fmt.Sprintf("team/repo-%03d", i)
	}
	e := &Engine{db: State{Mode: "live", Tasks: make([]*Task, tasks)}}
	for i := range e.db.Tasks {
		at := first.AddDate(0, 0, i/repos%days).Add(time.Duration(i) * time.Second)
		task := queryFixture(i+1, at)
		task.Repo, task.Status, task.Attempt = names[i%repos], "merged", 2
		task.Updated = at.Add(time.Minute)
		task.Calls = make([]CallRecord, perTask)
		for j := range task.Calls {
			role := roles[j%len(roles)]
			task.Calls[j] = CallRecord{
				Time: at.Add(time.Duration(j+1) * 5 * time.Second), Attempt: j/len(roles) + 1,
				Stage: role.stage, Name: role.name, Provider: "default", Model: "model-v1",
				Status: "ok", Duration: 2000, Usage: usage, Cost: charge,
			}
			task.Cost += charge
		}
		e.db.Tasks[i] = task
	}
	actor := AdminEntry()
	e.day()
	b.Run("full", func(b *testing.B) {
		var v TaskView
		var err error
		b.ReportAllocs()
		for b.Loop() {
			v, err = e.TokenHistoryView(actor, "")
			if err != nil || len(v.Body) == 0 {
				b.Fatal("missing history", err)
			}
		}
		b.ReportMetric(float64(len(v.Body)), "response-B")
		var h historySample
		if err := json.Unmarshal(v.Body, &h); err != nil || h.Partial || h.View != "token_history" || len(h.Rows) != repos*days {
			b.Fatal("unexpected history", err, len(h.Rows), h.Partial)
		}
		n := tasks * perTask / (repos * days)
		for i, r := range h.Rows {
			if r.Day != first.AddDate(0, 0, i/repos).Format(time.DateOnly) || r.Repo != names[i%repos] || r.Kind != "task" ||
				r.Calls != n || r.Input != usage.Input*n || r.Output != usage.Output*n || r.Read != usage.CacheRead*n || r.Write != usage.CacheWrite*n ||
				r.Coverage.Known != int64(n) || r.Coverage.Reported != int64(n) || math.Abs(r.Cost-float64(n)*charge) > 1e-10 ||
				r.Failed != 0 || r.Estimated != 0 || r.Missing != 0 || r.Archived != 0 || r.ArchivedUsage != nil {
				b.Fatalf("incorrect bucket %d: %+v", i, r)
			}
		}
	})
	b.Run("304", func(b *testing.B) {
		prior, err := e.TokenHistoryView(actor, "")
		if err != nil || prior.ETag == "" || prior.StateTag == "" || len(prior.Body) == 0 {
			b.Fatal("missing history validator", err)
		}
		var v TaskView
		b.ReportAllocs()
		for b.Loop() {
			v, err = e.TokenHistoryView(actor, prior.ETag)
			if err != nil || v.Body != nil || v.ETag != prior.ETag || v.StateTag != prior.StateTag {
				b.Fatal("history revalidation failed", err)
			}
		}
		b.ReportMetric(float64(len(v.Body)), "response-B")
	})
	// Use the same corpus for the dashboard with its last UTC day visible.
	// A future persisted day avoids a wall-clock rollover during a run.
	today := now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 2)
	shift := today.Sub(first.AddDate(0, 0, days-1))
	e.dayAt(today)
	for _, task := range e.db.Tasks {
		task.Created = task.Created.Add(shift)
		task.Updated = task.Updated.Add(shift)
		for i := range task.Calls {
			task.Calls[i].Time = task.Calls[i].Time.Add(shift)
		}
	}
	b.Run("today", func(b *testing.B) {
		var v TaskView
		var err error
		b.ReportAllocs()
		for b.Loop() {
			v, err = e.TokenTodayView(actor, "")
			if err != nil || len(v.Body) == 0 {
				b.Fatal("missing dashboard response", err)
			}
		}
		b.ReportMetric(float64(len(v.Body)), "response-B")
		var got tokenToday
		n := int64(tasks * perTask / days)
		if json.Unmarshal(v.Body, &got) != nil || got.Partial || got.View != "token_today" || got.Day != today.Format(time.DateOnly) ||
			got.Calls != n || got.Input != int64(usage.Input)*n || got.Output != int64(usage.Output)*n || got.Archived != 0 {
			b.Fatalf("unexpected dashboard totals: %+v", got)
		}
	})
	b.Run("month", func(b *testing.B) {
		var v TaskView
		var err error
		b.ReportAllocs()
		for b.Loop() {
			v, err = e.TokenMonthView(actor, "")
			if err != nil || len(v.Body) == 0 {
				b.Fatal("missing month response", err)
			}
		}
		b.ReportMetric(float64(len(v.Body)), "response-B")
		var got tokenMonth
		n := int64(tasks * perTask / days * min(today.Day(), days))
		firstOfMonth := today.AddDate(0, 0, 1-today.Day()).Format(time.DateOnly)
		if json.Unmarshal(v.Body, &got) != nil || got.Partial || got.View != "token_month" || got.From != firstOfMonth ||
			got.Day != today.Format(time.DateOnly) || got.Calls != n || got.Input != int64(usage.Input)*n ||
			got.Output != int64(usage.Output)*n || math.Abs(got.Cost-float64(n)*charge) > 1e-9 {
			b.Fatalf("unexpected month totals: %+v", got)
		}
	})
}
