package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type entry struct {
	Level    string
	Msg      string
	Service  Service
	ID       string `json:"request_id"`
	Method   string
	Route    string
	Status   int
	Duration int64 `json:"duration_ms"`
}

func TestRunnerFailureLog(t *testing.T) {
	var b bytes.Buffer
	logger, err := New(Runner, "json", "error", &b)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"daemon", "cpu", "image", "timeout", "canceled", "listen", "private/file\nsecret"} {
		b.Reset()
		logger.RunnerFailure(reason)
		var row struct{ Level, Service, Msg, Reason string }
		if reason == "private/file\nsecret" {
			reason = "unknown"
		}
		if json.Unmarshal(b.Bytes(), &row) != nil || row.Msg != "service_failed" || row.Level != "ERROR" ||
			row.Service != "runner" || row.Reason != reason || strings.Contains(b.String(), "private") {
			t.Fatalf("incorrect runner failure record for %s", reason)
		}
	}
	for _, level := range []string{"info", "off"} {
		b.Reset()
		logger, err = New(Runner, "text", level, &b)
		if err != nil {
			t.Fatal(err)
		}
		logger.RunnerFailure("timeout")
		if level == "off" && b.Len() != 0 || level == "info" && !strings.Contains(b.String(), "level=ERROR msg=service_failed service=runner reason=timeout") {
			t.Fatalf("runner ignored %q logging settings", level)
		}
	}
}

func readEntries(t *testing.T, b *bytes.Buffer) []entry {
	t.Helper()
	var entries []entry
	for _, row := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if row == "" {
			continue
		}
		var e entry
		if json.Unmarshal([]byte(row), &e) != nil || e.Level == "" || e.Msg == "" || e.Service == "" {
			t.Fatal("invalid record")
		}
		entries = append(entries, e)
	}
	return entries
}

func TestLevelsAndDestinations(t *testing.T) {
	for _, tc := range []struct {
		level string
		want  int
	}{
		{"debug", 4}, {"", 3}, {"info", 3}, {" WARN ", 2}, {"error", 1}, {"off", 0},
	} {
		var b bytes.Buffer
		logger, err := New(Runner, "json", tc.level, &b)
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range []int{200, 202, 403, 500} {
			method, path := "POST", "/v1/test"
			if code == 200 {
				method, path = "GET", "/healthz"
			}
			h := logger.Runner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != code || len(w.Header().Get("X-Request-ID")) != 32 {
				t.Fatal("logging changed HTTP behavior")
			}
		}
		if n := len(readEntries(t, &b)); n != tc.want {
			t.Errorf("level %q: %d records, want %d", tc.level, n, tc.want)
		}
	}
	var b bytes.Buffer
	logger, err := New(Control, "", "", &b)
	if err != nil {
		t.Fatal(err)
	}
	logger.HTTPErrorLog().Print("peer https://private.test bearer=private\r\nline")
	if !strings.Contains(b.String(), "level=ERROR msg=internal_diagnostic service=control") || strings.Contains(b.String(), "private") {
		t.Fatal("unsafe diagnostic")
	}
	for _, tc := range []struct {
		s             Service
		format, level string
	}{
		{Control, "json", "private"}, {Control, "private", "off"}, {"private", "json", "info"},
	} {
		if _, err := New(tc.s, tc.format, tc.level, &b); err == nil || strings.Contains(err.Error(), "private") {
			t.Error("bad configuration was accepted or echoed")
		}
	}
}

func TestStartupAndLibraryRedaction(t *testing.T) {
	// Configure only mutates process state before startup. Restore it for other tests.
	prior, output := current.Load(), log.Writer()
	t.Cleanup(func() { current.Store(prior); log.SetOutput(output) })
	t.Setenv("FORGEPILOT_LOG_LEVEL", "off")
	t.Setenv("FORGEPILOT_LOG_FORMAT", "json")
	if err := Configure(Control); err != nil || Current() != silent {
		t.Fatal("environment ignored")
	}
	t.Setenv("FORGEPILOT_LOG_LEVEL", "secret-value")
	if err := Configure(Control); err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatal("invalid level disclosure")
	}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Bool("check", false, "")
	if _, err := ParseFlags(fs, []string{"-check=secret-value"}); err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatal("invalid argument disclosure")
	}
	var b bytes.Buffer
	logger, err := New(Control, "json", "debug", &b)
	if err != nil {
		t.Fatal(err)
	}
	current.Store(logger)
	log.SetOutput(redactedWriter{logger})
	log.Print("Bearer private-value\nhttps://private/url")
	for i := range events {
		Record(Event(i))
	}
	Record(Event(255))
	if strings.Contains(b.String(), "private") || len(readEntries(t, &b)) != len(events)+1 {
		t.Fatal("runtime event leak or unexpected count")
	}
}

func TestConcurrentRequestIdentity(t *testing.T) {
	var b bytes.Buffer
	l, err := New(Control, "json", "debug", &b)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(202)
		_, _ = io.WriteString(w, "private input")
	})
	h := l.Web(mux, mux)
	var wg sync.WaitGroup
	const n = 128
	ids := make(chan string, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/api/tasks/private-path?token=private-query", nil)
			r.Pattern = "private-pattern"
			r.Header.Set("X-Request-ID", "private-id")
			h.ServeHTTP(w, r)
			ids <- w.Header().Get("X-Request-ID")
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	validID := regexp.MustCompile("^[0-9a-f]{32}$")
	for id := range ids {
		if seen[id] || !validID.MatchString(id) {
			t.Fatal("invalid request ID")
		}
		seen[id] = true
	}
	for _, e := range readEntries(t, &b) {
		if !seen[e.ID] || e.Method != "POST" || e.Route != "/api/tasks/{id}" || e.Status != 202 || e.Duration < 0 {
			t.Fatal("wrong request association")
		}
		delete(seen, e.ID)
	}
	if len(seen) > 0 || strings.Contains(b.String(), "private") {
		t.Fatal("missing or unsafe log record")
	}
}

type plain struct{ http.ResponseWriter }
type errorStream struct{ *httptest.ResponseRecorder }

func (w errorStream) FlushError() error { return io.ErrClosedPipe }

func TestFlushAndStatus(t *testing.T) {
	var b bytes.Buffer
	l, _ := New(Runner, "json", "debug", &b)
	plainWriter := plain{httptest.NewRecorder()}
	flushWriter := httptest.NewRecorder()
	brokenWriter := errorStream{httptest.NewRecorder()}
	handlers := []http.HandlerFunc{
		func(w http.ResponseWriter, r *http.Request) {
			if _, ok := w.(http.Flusher); ok {
				t.Error("fabricated streaming capability")
			}
			w.WriteHeader(403)
			w.WriteHeader(500)
		},
		func(w http.ResponseWriter, r *http.Request) {
			if _, ok := w.(http.Flusher); !ok {
				t.Fatal("missing Flusher")
			}
			_, _ = w.Write([]byte("event: state\n\n"))
			if http.NewResponseController(w).Flush() != nil || !flushWriter.Flushed {
				t.Fatal("event not flushed")
			}
		},
		func(w http.ResponseWriter, r *http.Request) {
			if http.NewResponseController(w).Flush() != io.ErrClosedPipe {
				t.Error("flush error swallowed")
			}
		},
		func(w http.ResponseWriter, r *http.Request) {},
	}
	for i, w := range []http.ResponseWriter{plainWriter, flushWriter, brokenWriter, httptest.NewRecorder()} {
		l.Runner(handlers[i]).ServeHTTP(w, httptest.NewRequest("POST", "/v1/test", nil))
	}
	entries := readEntries(t, &b)
	if len(entries) != 4 || entries[0].Status != 403 || entries[1].Status != 200 || entries[2].Status != 200 || entries[3].Status != 200 {
		t.Fatal("incorrect final status")
	}
}

func TestPanicAndCancellation(t *testing.T) {
	var b bytes.Buffer
	l, _ := New(Control, "json", "debug", &b)
	serve := func(f http.HandlerFunc, aborted bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r := httptest.NewRequestWithContext(ctx, "PRIVATE-METHOD", "/private?token=private", nil)
		func() {
			defer func() {
				p := recover()
				if (aborted && p != http.ErrAbortHandler) || (!aborted && p != nil) {
					t.Error("unsafe panic response")
				}
			}()
			l.Web(http.NewServeMux(), f).ServeHTTP(w, r)
		}()
		return w
	}
	w := serve(func(w http.ResponseWriter, _ *http.Request) { panic("private credential") }, false)
	if w.Code != 500 || !strings.Contains(w.Body.String(), w.Header().Get("X-Request-ID")) || strings.Contains(w.Body.String(), "private") {
		t.Fatal("unsafe internal error")
	}
	w = serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202); panic([]string{"private panic"}) }, true)
	if w.Code != 202 || w.Body.Len() != 0 {
		t.Fatal("rewrote committed stream")
	}
	serve(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, true)
	serve(func(http.ResponseWriter, *http.Request) {}, false)
	entries := readEntries(t, &b)
	if len(entries) != 4 || entries[0].Msg != "http_panic" || entries[0].Status != 500 || entries[1].Status != 202 || entries[1].Level != "ERROR" ||
		entries[2].Msg != "http_aborted" || entries[3].Msg != "http_cancelled" || entries[3].Status != 0 ||
		strings.Contains(b.String(), "private") || strings.Contains(b.String(), "PRIVATE") {
		t.Fatal("unsafe exception telemetry")
	}
}
