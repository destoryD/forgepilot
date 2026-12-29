package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

// A pipe preserves real HTTP body framing and backpressure without opening
// a socket, so this test also works in restricted build environments.
type streamRecorder struct {
	*httptest.ResponseRecorder
	writer *io.PipeWriter
	ready  chan struct{}
	sent   bool
}

func (r *streamRecorder) Flush() {
	r.ResponseRecorder.Flush()
	if !r.sent {
		close(r.ready)
		r.sent = true
	}
	_, _ = r.writer.Write(r.Body.Bytes())
	r.Body.Reset()
}

func TestEventStreamAndConditionalSnapshots(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	key, entry, err := e.MintToken("reader", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(e, "private-root")
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	get := func(route, credential, tag string, code int) *http.Response {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "http://localhost"+route, nil)
		req.Header.Set("Authorization", "Bearer "+credential)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		resp := rec.Result()
		if resp.StatusCode != code {
			resp.Body.Close()
			t.Fatalf("%s = %d", route, resp.StatusCode)
		}
		return resp
	}
	first := get("/api/state", key, "", 200)
	tag := first.Header.Get("ETag")
	if len(tag) < 20 {
		t.Fatal("opaque version missing")
	}
	first.Body.Close()
	same := get("/api/v1/state", key, tag, 304)
	if body, err := io.ReadAll(same.Body); err != nil || len(body) != 0 || same.Header.Get("ETag") != tag {
		t.Fatal("unchanged snapshot was transferred")
	}
	same.Body.Close()
	get("/api/events", "invalid", "", 401).Body.Close()
	request := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/events", nil)
	request.Header.Set("Authorization", "Bearer "+key)
	body, writer := io.Pipe()
	defer body.Close()
	w := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), writer: writer, ready: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { _ = body.CloseWithError(ctx.Err()) })
	defer stop()
	go func() {
		defer writer.Close()
		h.ServeHTTP(w, request)
	}()
	select {
	case <-w.ready:
	case <-ctx.Done():
		t.Fatal("missing stream")
	}
	stream := w.Result()
	if stream.StatusCode != 200 {
		t.Fatal(stream.StatusCode)
	}
	if !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") || stream.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal("stream headers")
	}
	reader := bufio.NewReader(body)
	read := func(want string) {
		t.Helper()
		var event string
		for i := 0; i < 3; i++ {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			event += line
		}
		if event != want {
			t.Fatalf("event %q", event)
		}
	}
	read("event: state\ndata: " + tag + "\n\n")
	if err := e.Create("demo/checkout", "Private title", "Private description"); err != nil {
		t.Fatal(err)
	}
	next := get("/api/state", key, tag, 200)
	newTag := next.Header.Get("ETag")
	next.Body.Close()
	if newTag == tag {
		t.Fatal("mutation retained old tag")
	}
	read("event: state\ndata: " + newTag + "\n\n")
	if err := e.RevokeToken(entry.ID); err != nil {
		t.Fatal(err)
	}
	read("event: expired\ndata: logout\n\n")
	if tail, err := io.ReadAll(reader); err != nil || len(tail) != 0 {
		t.Fatal("revoked stream did not close")
	}
	get("/api/state", key, newTag, 401).Body.Close()
}
