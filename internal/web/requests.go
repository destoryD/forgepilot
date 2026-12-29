package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Budget maps are local to a handler. Only a direct peer address or an authenticated
// principal is used. Untrusted proxy headers must not select buckets.
type requestLimits struct {
	mu             sync.Mutex
	failed, writes map[string]window
	clock          func() time.Time
}

type window struct {
	end   time.Time
	count int
}

func newRequestLimits() *requestLimits {
	return &requestLimits{failed: make(map[string]window), writes: make(map[string]window), clock: time.Now}
}

func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (l *requestLimits) allow(w http.ResponseWriter, buckets map[string]window, key string, limit int, charge bool) bool {
	l.mu.Lock()
	now := l.clock()
	if _, ok := buckets[key]; !ok && len(buckets) >= 4096 {
		for k, b := range buckets {
			if !now.Before(b.end) {
				delete(buckets, k)
			}
		}
		// Keep a shared bucket for overflow peers without evicting active counters.
		if len(buckets) >= 4096 {
			key = "*"
		}
	}
	win := buckets[key]
	if !now.Before(win.end) {
		win = window{end: now.Add(time.Minute)}
	}
	allowed := win.count < limit
	if charge && allowed {
		win.count++
		buckets[key] = win
	}
	l.mu.Unlock()
	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int((win.end.Sub(now)+time.Second-1)/time.Second))))
		reply(w, http.StatusTooManyRequests, "error", "请求过于频繁，请稍后重试")
	}
	return allowed
}

// json.Decoder alone accepts null for structs, duplicate keys, and ambiguous
// spellings of a field. Check the entire tree before decoding into live defaults.
func validObject(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var walk func(int) bool
	walk = func(depth int) bool {
		if depth > 32 {
			return false
		}
		tok, err := dec.Token()
		if err != nil || depth == 0 && tok != json.Delim('{') {
			return false
		}
		switch tok {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				token, err := dec.Token()
				key, ok := token.(string)
				if err != nil || !ok {
					return false
				}
				name := strings.ToUpper(key)
				if seen[name] || !walk(depth+1) {
					return false
				}
				seen[name] = true
			}
			end, err := dec.Token()
			return err == nil && end == json.Delim('}')
		case json.Delim('['):
			for dec.More() {
				if !walk(depth + 1) {
					return false
				}
			}
			end, err := dec.Token()
			return err == nil && end == json.Delim(']')
		}
		return true
	}
	if !walk(0) {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

func requestObject(w http.ResponseWriter, r *http.Request, dest any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		reply(w, 413, "error", "请求超过 128 KiB")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || !validObject(raw) || dec.Decode(dest) != nil {
		reply(w, 400, "error", "请求格式有误")
		return false
	}
	return true
}

func errorCode(status int) string {
	switch status {
	case 400:
		return "bad_request"
	case 401:
		return "unauthorized"
	case 403:
		return "forbidden"
	case 404:
		return "not_found"
	case 405:
		return "method_not_allowed"
	case 409:
		return "conflict"
	case 413:
		return "body_too_large"
	case 415:
		return "unsupported_media_type"
	case 429:
		return "rate_limited"
	case 503:
		return "unavailable"
	}
	return "internal_error"
}
