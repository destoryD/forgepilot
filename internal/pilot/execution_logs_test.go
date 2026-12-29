package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func fixtureLogs(e *Engine, count, per int) {
	at := time.Unix(1700000000, 0).UTC()
	for i := 0; i < count; i++ {
		job := queryFixture(i, at)
		job.Title = fmt.Sprintf("Verify input for module %d", i)
		for j := 0; j < per; j++ {
			when := at.Add(time.Duration(j) * time.Second)
			job.Logs = append(job.Logs, Event{Time: when, Message: fmt.Sprintf("验证第 %d 轮改动", j+1)})
			job.Calls = append(job.Calls, CallRecord{Time: when, Attempt: j + 1, Status: "ok", Name: "QA", Model: "review-v2", Stage: "review", Provider: "default", Cost: .25, Duration: 31})
		}
		e.db.Tasks = append(e.db.Tasks, job)
	}
}

func readLogs(t *testing.T, e *Engine, a AccessEntry, q LogQuery) logPage {
	t.Helper()
	view, err := e.QueryLogs(t.Context(), a, q, "")
	if err != nil {
		t.Fatal(err)
	}
	var p logPage
	if json.Unmarshal(view.Body, &p) != nil || p.Events == nil {
		t.Fatal("invalid page")
	}
	return p
}

func TestExecutionLogPaginationAndFilters(t *testing.T) {
	e := offline(t)
	fixtureLogs(e, 3, 5)
	a := AdminEntry()
	q := LogQuery{Limit: 4}
	seen := map[string]bool{}
	last := now()
	for {
		p := readLogs(t, e, a, q)
		if p.Total != 30 || len(p.Events) > 4 || len(p.Events) == 0 {
			t.Fatal("count", p)
		}
		for _, row := range p.Events {
			key := row.Time.String() + row.Task + row.Kind
			if seen[key] || row.Time.After(last) {
				t.Fatal("skipped or repeated tie", row)
			}
			seen[key] = true
			last = row.Time
		}
		if p.Next == "" {
			break
		}
		q.Cursor = p.Next
	}
	if len(seen) != 30 {
		t.Fatal("missing rows")
	}
	if p := readLogs(t, e, a, LogQuery{Repo: "demo/checkout", Kind: "call", Agent: "qa", Q: "REVIEW-V2", Task: "0000"}); p.Total != 15 || *p.Events[0].Cost != .25 || *p.Events[0].Duration != 31 {
		t.Fatal(p)
	}
	if p := readLogs(t, e, a, LogQuery{Task: e.db.Tasks[0].ID, Kind: "log", Q: "第 2"}); p.Total != 1 || p.Events[0].Cost != nil {
		t.Fatal(p)
	}
	v, err := e.QueryLogs(t.Context(), a, q, "")
	if err != nil {
		t.Fatal(err)
	}
	cached, err := e.QueryLogs(t.Context(), a, q, v.ETag)
	if err != nil || cached.Body != nil || cached.StateTag != v.StateTag {
		t.Fatal(err)
	}
	other := AccessEntry{ID: "someone", Role: "operator", Scope: "all"}
	if _, err = e.QueryLogs(t.Context(), other, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("cross-user cursor", err)
	}
	q.Q = "changed"
	if _, err = e.QueryLogs(t.Context(), a, q, ""); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("different search", err)
	}
	q.Q = ""
	if err = e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if _, err = e.QueryLogs(t.Context(), a, q, v.ETag); !errors.Is(err, ErrStaleTaskCursor) {
		t.Fatal("stale", err)
	}
}

func TestExecutionLogScopeRedactionAndInterrupt(t *testing.T) {
	e := offline(t)
	fixtureLogs(e, 3, 1)
	visible, hidden, private := e.db.Tasks[0], e.db.Tasks[1], e.db.Tasks[2]
	visible.Logs[0].Message = "token=credentials-must-not-leak"
	visible.Title = "password: private-title"
	visible.Calls[0].Model = "ghp_something1234567890"
	visible.Description = "detail-only"
	hidden.PathInfo.Origin = []string{"restricted/secret.txt"}
	hidden.Logs[0].Message = "private path message"
	private.Repo = "group/other"
	e.cfg.Repos = append(e.cfg.Repos, Repo{Name: private.Repo, Base: "main", Paths: []string{"src/"}})
	who := AccessEntry{ID: "operator", Role: "operator", Scope: "selected", Repositories: []string{visible.Repo}}
	body, err := e.QueryLogs(t.Context(), who, LogQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"credentials-must", "private-title", "private path", "something123", "detail-only", private.ID, hidden.ID} {
		if bytes.Contains(body.Body, []byte(word)) || readLogs(t, e, who, LogQuery{Q: word}).Total != 0 {
			t.Fatal("revealed a private value")
		}
	}
	if readLogs(t, e, who, LogQuery{}).Total != 2 || readLogs(t, e, AdminEntry(), LogQuery{}).Total != 4 {
		t.Fatal("visibility mismatch")
	}
	if !strings.Contains(visible.Logs[0].Message, "credentials-must") {
		t.Fatal("redaction mutated state")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.QueryLogs(ctx, who, LogQuery{}, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	e.logReaders = 2
	if _, err := e.QueryLogs(t.Context(), who, LogQuery{}, ""); !errors.Is(err, ErrLogBusy) {
		t.Fatal("no overload protection")
	}
}

func TestExecutionLogConcurrentSnapshots(t *testing.T) {
	e := offline(t)
	fixtureLogs(e, 2, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 160; i++ {
			e.mu.Lock()
			t := e.db.Tasks[i%2]
			t.move("running", "processing")
			t.Calls = append(t.Calls, CallRecord{Time: now(), Attempt: i + 2, Name: "worker", Model: "writer", Stage: "code", Status: "ok"})
			e.invalidateView()
			e.mu.Unlock()
		}
	}()
	for range 25 {
		if p := readLogs(t, e, AdminEntry(), LogQuery{Q: "worker"}); p.Total > 160 {
			t.Fatal("inconsistent count")
		}
	}
	<-done
	if p := readLogs(t, e, AdminEntry(), LogQuery{Q: "worker"}); p.Total != 160 || len(p.Events) != 25 {
		t.Fatal(p.Total)
	}
}

func BenchmarkExecutionLogs(b *testing.B) {
	e := &Engine{cfg: Config{Repos: []Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}}}}}
	fixtureLogs(e, 1000, 25)
	e.invalidateView()
	for _, s := range []string{"", "REVIEW-v2"} {
		b.Run("search-"+s, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := e.QueryLogs(b.Context(), AdminEntry(), LogQuery{Q: s}, ""); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
