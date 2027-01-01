package web

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestSummaryGzipOffers(t *testing.T) {
	if compressSummary(make([]byte, 16383)) != nil || compressSummary(make([]byte, 16384)) == nil {
		t.Fatal("unexpected gzip size threshold")
	}
	for _, tc := range []struct {
		fields []string
		ok     bool
	}{
		{nil, false}, {[]string{"*"}, false}, {[]string{"br, gzip, deflate"}, true},
		{[]string{"GZip;Q=0.004"}, true}, {[]string{"br", "gzip ; q=1.000"}, true},
		{[]string{"gzip;q=0.2", "IDENTITY;q=0.3"}, false}, {[]string{"identity;q=0.25, gzip;q=0.25"}, true},
		{[]string{"gzip, gzip;q=0"}, false}, {[]string{"x-gzip, notgzip"}, false},
	} {
		if acceptsSummaryGzip(http.Header{"Accept-Encoding": tc.fields}) != tc.ok {
			t.Fatal(tc.fields)
		}
	}
	for _, value := range []string{"0", "0.000", "1.001", "0.0001", "-1", "NaN", "1;q=0", "1e0", ""} {
		if acceptsSummaryGzip(http.Header{"Accept-Encoding": {"gzip;q=" + value + ", *"}}) {
			t.Fatal("accepted invalid or disabled gzip", value)
		}
	}
}

func TestSummaryGzipConcurrent(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			// Each response must remain intact even after the writer is
			// returned and reused for an unrelated viewer.
			for j := range 5 {
				source := bytes.Repeat([]byte(fmt.Sprintf("viewer-%d-%d", i, j)), 4096)
				z, err := gzip.NewReader(bytes.NewReader(compressSummary(source)))
				if err != nil {
					t.Fatal(err)
				}
				actual, err := io.ReadAll(z)
				if err != nil || z.Close() != nil || !bytes.Equal(actual, source) {
					t.Fatal("concurrent response mismatch", err)
				}
			}
		})
	}
}

func addSummaryTasks(t testing.TB, e *pilot.Engine, n int) {
	t.Helper()
	for start := 0; start < n; start += 100 {
		req := pilot.BulkTaskRequest{IdempotencyKey: fmt.Sprintf("summary-size-%08d", start)}
		for i := start; i < min(n, start+100); i++ {
			req.Items = append(req.Items, pilot.BulkTaskItem{Repo: "demo/checkout", Title: fmt.Sprintf("核对编号 %d 的退款状态和回归用例", i)})
		}
		if result, err := e.BulkTasks(pilot.AdminEntry(), req, false); err != nil || result.Created != len(req.Items) {
			t.Fatal(result.Created, err)
		}
	}
}

func TestDashboardSummaryGzip(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Daily = 200
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const root = "root-fixture"
	h := Handler(e, root)
	reader, _, err := e.MintForRepos("reader", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(key, path, offer, tag string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+key)
		if offer != "" {
			r.Header.Set("Accept-Encoding", offer)
		}
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, code, w.Code)
		}
		if strings.HasSuffix(path, "state?view=summary") && code < 400 &&
			(w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("ETag") == "" || w.Header().Get("X-State-Tag") == "") {
			t.Fatal("missing representation headers", w.Header())
		}
		if code == 304 && (w.Body.Len() != 0 || w.Header().Get("ETag") != tag) {
			t.Fatal("bad 304")
		}
		return w
	}
	const path = "state?view=summary"
	small := get(reader, path, "gzip", "", 200)
	if small.Header().Get("Content-Encoding") != "" {
		t.Fatal("encoded empty list")
	}
	get(reader, path, "gzip", small.Header().Get("ETag"), 304)
	addSummaryTasks(t, e, 75)
	if err := e.Create("demo/private", "hidden-row", ""); err != nil {
		t.Fatal(err)
	}
	plain := get(reader, path, "gzip;q=0", "", 200)
	size := plain.Body.Len()
	if size < minSummaryGzip || plain.Header().Get("Content-Encoding") != "" {
		t.Fatal("bad fixture", size)
	}
	zipped := get(reader, "v1/"+path, "br, gzip", plain.Header().Get("ETag"), 200)
	tag := zipped.Header().Get("ETag")
	if zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Body.Len() >= size ||
		tag == plain.Header().Get("ETag") || zipped.Header().Get("X-State-Tag") != plain.Header().Get("X-State-Tag") {
		t.Fatal("invalid coded representation", zipped.Header())
	}
	decode := func(w *httptest.ResponseRecorder) []byte {
		z, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(z)
		if err != nil || z.Close() != nil {
			t.Fatal("invalid gzip stream", err)
		}
		return body
	}
	if body := decode(zipped); !bytes.Equal(body, plain.Body.Bytes()) || bytes.Contains(body, []byte("hidden-row")) {
		t.Fatal("summary or scope changed")
	}
	get(reader, path, "gzip", tag, 304)
	get(reader, path, "", plain.Header().Get("ETag"), 304)
	if body := get(reader, path, "identity", tag, 200); !bytes.Equal(body.Body.Bytes(), plain.Body.Bytes()) {
		t.Fatal("unexpected coded response for identity")
	}
	if body := decode(get(root, path, "gzip", tag, 200)); !bytes.Contains(body, []byte("hidden-row")) {
		t.Fatal("admin missing its own rows")
	}
	// Reports now support gzip, but a summary tag must never satisfy a
	// report read or turn a request for identity into a compressed reply.
	const report = "state?view=report"
	uncompressed := get(root, report, "identity", tag, 200)
	if uncompressed.Header().Get("Content-Encoding") != "" || uncompressed.Body.Len() < minSummaryGzip ||
		!bytes.Equal(decode(get(root, report, "gzip", tag, 200)), uncompressed.Body.Bytes()) {
		t.Fatal("invalid report encoding or cross-view response", uncompressed.Body.Len())
	}
	for _, other := range []string{"state", "state?view=full", "tasks?limit=75"} {
		if get(root, other, "gzip", tag, 200).Header().Get("Content-Encoding") != "" {
			t.Fatal("unexpected encoding", other)
		}
	}
	get(reader, path+"&view=full", "gzip", tag, 400)
	if err := e.Create("demo/checkout", "updated-row", ""); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(decode(get(reader, path, "gzip", tag, 200)), []byte("updated-row")) {
		t.Fatal("missed update")
	}
}

func BenchmarkDashboardEncoding(b *testing.B) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = b.TempDir()
	cfg.Daily = 1200
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	addSummaryTasks(b, e, 1000)
	benchmarkViewEncoding(b, Handler(e, fixtureRoot), "state?view=summary")
}

func benchmarkViewEncoding(b *testing.B, h http.Handler, path string) {
	for _, mode := range []string{"identity", "gzip", "gzip-304"} {
		b.Run(mode, func(b *testing.B) {
			r := httptest.NewRequest("GET", "http://localhost/api/"+path, nil)
			r.Header.Set("Authorization", "Bearer "+fixtureRoot)
			r.Header.Set("Accept-Encoding", strings.TrimSuffix(mode, "-304"))
			initial := httptest.NewRecorder()
			h.ServeHTTP(initial, r)
			if initial.Code != 200 || initial.Header().Get("ETag") == "" ||
				(initial.Header().Get("Content-Encoding") == "gzip") != (mode != "identity") {
				b.Fatal("unexpected encoding", initial.Code, initial.Header())
			}
			expected := 200
			if mode == "gzip-304" {
				r.Header.Set("If-None-Match", initial.Header().Get("ETag"))
				expected = 304
			}
			b.ReportAllocs()
			var size int
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != expected {
					b.Fatal(w.Code)
				}
				size = w.Body.Len()
			}
			b.ReportMetric(float64(size), "response-B")
		})
	}
}
