package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"forgepilot/internal/jsoncheck"
	"forgepilot/internal/pilot"
)

// Per-handler buckets use direct peers, login name digests or authenticated
// identities. Do not select buckets using untrusted proxy headers.
type requestLimits struct {
	mu                        sync.Mutex
	failed, writes, passwords map[string]window
	clock                     func() time.Time
}

type window struct {
	end   time.Time
	count int
}

func newRequestLimits() *requestLimits {
	return &requestLimits{failed: make(map[string]window), writes: make(map[string]window), passwords: make(map[string]window), clock: time.Now}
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
func validObject(raw []byte) bool { return jsoncheck.Request(raw) }

func requestObject(w http.ResponseWriter, r *http.Request, dest any) bool {
	limit := int64(128)
	// Full admin drafts may include profiles, prompt templates and policies
	// for 256 repositories. Other endpoints retain their original limits.
	switch dest.(type) {
	case *pilot.Config, *pilot.SettingsPatch, *pilot.PromptPreviewRequest, *pilot.WorkflowPreviewRequest:
		limit = 512
	}
	if publicAccountRequest(r) {
		limit = 4
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit<<10))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		reply(w, 413, "error", "请求超过 "+strconv.FormatInt(limit, 10)+" KiB")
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
