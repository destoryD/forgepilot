package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// A paused live volume exercises real authorization and all projections
// without running a model, worker or external service.
func reportEncodingEngine(t testing.TB, repo, private string, state map[string]any) *pilot.Engine {
	t.Helper()
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "fixture", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice, cfg.Daily = 1, 1, 150
	for _, name := range []string{repo, private, "demo/empty"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	// The accounting day never moves backward. Pin the fixture through
	// midnight so two reads cannot observe different day boundaries.
	now := time.Now().UTC().AddDate(0, 0, 1)
	var rows []map[string]any
	add := func(days int, name, kind string) {
		rows = append(rows, map[string]any{
			"day": now.AddDate(0, 0, -days).Format(time.DateOnly), "repo": name, "kind": kind,
			"calls": 4, "missing": 1, "estimated": 1, "failed": 0, "input": 30, "output": 12,
			"read": 10, "write": 1, "cost_usd": 0.01,
		})
	}
	for i := range 100 {
		add(i, repo, "task")
	}
	add(0, private, "task")
	add(0, repo, "planning")
	state["schema_version"], state["mode"], state["paused"] = 10, "live", true
	state["day"], state["token_archive"] = now.Format(time.DateOnly), map[string]any{"rows": rows}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var offline struct{ pilot.Forge }
	e, err := pilot.Open(cfg, offline, &agent.Client{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Error("report read started a test job")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func reportEncodingTasks(repo string, count int) []*pilot.Task {
	start := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	tasks := make([]*pilot.Task, count)
	for i := range tasks {
		id := fmt.Sprintf("%016x", i+1)
		at := start.Add(time.Duration(i) * time.Hour)
		task := &pilot.Task{ID: id, Key: id, Source: "manual", Repo: repo, Base: "main", Title: "example " + id,
			Branch: "forgepilot/" + id, Max: 3,
			Status: "merged", Created: at, Updated: at.Add(time.Minute), Archived: i%2 == 0, Attempt: 1, Cost: .008}
		for j := range 8 {
			task.Calls = append(task.Calls, pilot.CallRecord{
				Time: at.Add(time.Duration(j) * time.Second), Stage: "code", Provider: "default", Model: "model-a",
				Attempt: 1, Name: "writer", Status: "ok", Duration: int64(313 + i + j), Cost: .001,
				Usage: agent.Usage{Input: 800 + i, Output: 120 + j, CacheRead: 500},
			})
		}
		tasks[i] = task
	}
	return tasks
}

func benchmarkReceiptEncoding(b *testing.B, view string) {
	const repo = "demo/checkout"
	e := reportEncodingEngine(b, repo, "demo/private", map[string]any{"tasks": reportEncodingTasks(repo, 1000)})
	benchmarkViewEncoding(b, Handler(e, fixtureRoot), "state?view="+view)
}

func BenchmarkReportEncoding(b *testing.B) { benchmarkReceiptEncoding(b, "report") }
func BenchmarkUsageEncoding(b *testing.B)  { benchmarkReceiptEncoding(b, "usage") }

func TestReportEncoding(t *testing.T) {
	const repo, private = "demo/checkout", "demo/private"
	// Exercise both repeated labels and tasks with no calls. The same
	// authorized data must exceed the gzip threshold in both wire formats.
	e := reportEncodingEngine(t, repo, private, map[string]any{"tasks": reportEncodingTasks(repo, 24)})
	addSummaryTasks(t, e, 100)
	mint := func(name string, repos ...string) string {
		t.Helper()
		key, _, err := e.MintForRepos(name, "viewer", 1, repos)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	reader, empty, global := mint("checkout", repo), mint("empty", "demo/empty"), mint("global")
	h := Handler(e, fixtureRoot)
	type reply struct {
		tag, state string
		body       []byte
		wireSize   int
	}
	get := func(key, path, offer, prior string, status int, coding string) reply {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost/api/"+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if offer != "" {
			req.Header.Set("Accept-Encoding", offer)
		}
		if prior != "" {
			req.Header.Set("If-None-Match", prior)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		hdr := w.Header()
		r := reply{hdr.Get("ETag"), hdr.Get("X-State-Tag"), w.Body.Bytes(), w.Body.Len()}
		if w.Code != status || hdr.Get("Cache-Control") != "no-store" || hdr.Get("Content-Encoding") != coding {
			t.Fatalf("%s offer %q: got %d %v, want %d encoding %q and no-store", path, offer, w.Code, hdr, status, coding)
		}
		if status == 401 {
			if r.tag != "" || r.state != "" || bytes.Contains(r.body, []byte(repo)) {
				t.Fatal("anonymous request exposed a report or validator")
			}
			return r
		}
		if hdr.Get("Vary") != "Accept-Encoding" || r.tag == "" || r.state == "" {
			t.Fatal("missing representation headers", path, hdr)
		}
		if status == 304 {
			if r.tag != prior || len(r.body) != 0 {
				t.Fatal("invalid revalidation", path)
			}
			return r
		}
		if coding == "gzip" {
			z, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := io.ReadAll(z)
			if err != nil || z.Close() != nil || len(decoded) < 16<<10 || len(decoded) <= len(r.body) {
				t.Fatal("invalid gzip stream or fixture size", path, err)
			}
			r.body = decoded
		}
		if !json.Valid(r.body) || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
			t.Fatal("expected JSON", path)
		}
		return r
	}

	const report, usage, history = "state?view=report", "state?view=usage", "tokens/history"
	before := map[string]reply{}
	for _, tc := range []struct{ path, prefix, planning string }{
		{report, `"report.`, `"planning_calls"`},
		{usage, `"usage.`, `"planning_calls"`},
		{history, `"tokens.`, `"kind":"planning"`},
	} {
		path := tc.path
		// A small negotiated response stays uncompressed but still has a
		// separate validator, allowing revalidation before serializing it.
		small := get(empty, path, "", "", 200, "")
		auto := get(empty, "v1/"+path, "gzip", small.tag, 200, "")
		if !strings.HasPrefix(auto.tag, `"auto.`) || auto.tag == small.tag || auto.state != small.state ||
			len(auto.body) >= 16<<10 || !bytes.Equal(auto.body, small.body) || bytes.Contains(auto.body, []byte(repo)) {
			t.Fatal("wrong small representation", path)
		}
		get(empty, path, "gzip", auto.tag, 304, "")
		if path == usage && (!bytes.Contains(small.body, []byte(`"labels":[]`)) || !bytes.Contains(small.body, []byte(`"tasks":[]`))) {
			t.Fatal("empty scope must receive empty arrays")
		}

		plain := get(reader, path, "", auto.tag, 200, "")
		zipped := get(reader, "v1/"+path, "br, GZip", plain.tag, 200, "gzip")
		if !strings.HasPrefix(plain.tag, tc.prefix) || zipped.tag != `"auto.`+plain.tag[1:] ||
			zipped.state != plain.state || !bytes.Equal(zipped.body, plain.body) ||
			!bytes.Contains(plain.body, []byte(repo)) || bytes.Contains(plain.body, []byte(private)) {
			t.Fatal("changed report data, scope or state tag", path)
		}
		if get(reader, path, "gzip", zipped.tag, 304, "").state != plain.state ||
			get(reader, "v1/"+path, "gzip;q=0", plain.tag, 304, "").state != plain.state {
			t.Fatal("revalidation changed the event tag", path)
		}
		if got := get(reader, path, "gzip;q=0.1, identity;q=0.5", zipped.tag, 200, ""); got.tag != plain.tag || !bytes.Equal(got.body, plain.body) {
			t.Fatal("gzip validator matched identity", path)
		}

		// Root and an unrestricted viewer share the event stream, but
		// private planning calls may only appear in the root response.
		admin := get(fixtureRoot, path, "gzip", zipped.tag, 200, "gzip")
		viewer := get(global, path, "gzip", admin.tag, 200, "gzip")
		marker := []byte(tc.planning)
		if admin.state != viewer.state || admin.tag == viewer.tag || !bytes.Contains(admin.body, marker) ||
			bytes.Contains(viewer.body, marker) || bytes.Contains(zipped.body, marker) || !bytes.Contains(viewer.body, []byte(private)) {
			t.Fatal("planning scope lost during negotiation", path)
		}
		get("", "v1/"+path, "gzip", admin.tag, 401, "")
		if path == usage && (!strings.HasPrefix(admin.tag, `"auto.admin.usage.`) ||
			!bytes.Contains(admin.body, []byte(`"planning_calls":[]`)) || !bytes.Contains(plain.body, []byte(`"agent_calls":[]`))) {
			t.Fatal("wrong administrator validator or missing empty receipts")
		}
		if got := get(reader, path, "gzip", admin.tag, 200, "gzip"); !bytes.Equal(got.body, plain.body) || got.tag != zipped.tag {
			t.Fatal("admin validator reused for scoped reader", path)
		}
		before[path] = zipped
	}
	for source, prior := range before {
		for path, expected := range before {
			if source == path {
				continue
			}
			got := get(reader, path, "gzip", prior.tag, 200, "gzip")
			if got.tag != expected.tag || got.state != prior.state || !bytes.Equal(got.body, expected.body) {
				t.Fatalf("validator from %s changed %s", source, path)
			}
		}
	}
	full, compact := before[report], before[usage]
	checkUsageProjection(t, full.body, compact.body)
	if len(compact.body) >= len(full.body) || compact.wireSize >= full.wireSize {
		t.Fatalf("expected smaller usage response: report %d (%d gzip), usage %d (%d gzip)",
			len(full.body), full.wireSize, len(compact.body), compact.wireSize)
	}
	if err := e.Create(repo, "new task without usage", ""); err != nil {
		t.Fatal(err)
	}
	// A queued task changes the report and the state generation, but
	// contributes no model calls to the newly validated history.
	for path, prior := range before {
		next := get(reader, path, "gzip", prior.tag, 200, "gzip")
		if next.tag == prior.tag || next.state == prior.state || bytes.Equal(next.body, prior.body) != (path == history) {
			t.Fatal("wrong invalidation after enqueuing a task", path)
		}
	}
}
