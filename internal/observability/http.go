package observability

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Only accept a registered ServeMux pattern. A client controls the path,
// Request.Pattern on replay, HTTP method, query, host and every header.
// In particular CONNECT redirects may yield a raw path from mux.Handler.
func (l *Logger) Web(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := "unmatched"
		switch r.Method {
		case http.MethodHead, http.MethodGet, http.MethodPost:
			_, pattern := mux.Handler(r)
			verb, path, ok := strings.Cut(pattern, " ")
			if ok && (verb == "GET" || verb == "POST") {
				switch {
				case path != "/":
					route = path
				case !strings.HasPrefix(r.URL.Path, "/api/"):
					route = "static"
				}
			}
		}
		l.serve(w, r, route, next)
	})
}

// The runner dispatches by exact equality, without ServeMux redirects.
func (l *Logger) Runner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := "unmatched"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/healthz":
			route = "/healthz"
		case r.Method == http.MethodPost && r.URL.Path == "/v1/test":
			route = "/v1/test"
		}
		l.serve(w, r, route, next)
	})
}

// Record the first final status without buffering headers, bodies or streams.
type response struct {
	http.ResponseWriter
	status int
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if w.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
}
func (w *response) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

type flusher struct{ *response }

func (w flusher) Flush() { _ = w.FlushError() }
func (w flusher) FlushError() error {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (l *Logger) serve(w http.ResponseWriter, r *http.Request, route string, next http.Handler) {
	started := time.Now()
	var random [16]byte
	_, _ = rand.Read(random[:])
	id := hex.EncodeToString(random[:])
	w.Header().Set("X-Request-ID", id)
	dst := &response{ResponseWriter: w}
	var wrapped http.ResponseWriter = dst
	if _, ok := w.(http.Flusher); ok {
		wrapped = flusher{dst}
	}
	method := r.Method
	switch method {
	case "GET", "HEAD", "POST":
	default:
		method = "OTHER"
	}

	defer func() {
		problem := recover()
		abort := false
		message := "http_request"
		switch {
		case problem != nil:
			// Do not let net/http print a panic payload, stack or peer address.
			// A committed stream cannot be repaired with a second response.
			if problem == http.ErrAbortHandler || dst.status != 0 {
				abort = true
				message = "http_aborted"
			} else {
				header := w.Header()
				header.Del("Content-Length")
				header.Del("Content-Encoding")
				header.Set("X-Request-ID", id)
				header.Set("Content-Type", "application/json")
				header.Set("Cache-Control", "no-store")
				dst.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(dst, `{"error":"internal server error","code":"internal_error","request_id":"`+id+`"}`)
			}
			if problem != http.ErrAbortHandler {
				message = "http_panic"
			}
		case dst.status == 0 && r.Context().Err() != nil:
			message = "http_cancelled"
		case dst.status == 0:
			dst.status = http.StatusOK
		}

		level := slog.LevelInfo
		switch {
		case message == "http_panic" || dst.status >= 500:
			level = slog.LevelError
		case dst.status >= 400 || abort:
			level = slog.LevelWarn
		case route == "static" || route == "/healthz" || route == "/readyz" || route == "/api/state" || route == "/api/metrics":
			level = slog.LevelDebug
		}
		l.log.LogAttrs(r.Context(), level, message,
			slog.String("request_id", id), slog.String("method", method), slog.String("route", route),
			slog.Int("status", dst.status), slog.Int64("duration_ms", time.Since(started).Milliseconds()))
		if abort {
			panic(http.ErrAbortHandler)
		}
	}()
	next.ServeHTTP(wrapped, r)
}
