package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

func TestAPIVersionGuard(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "secret")
	request := func(path, body, token, ip string, want int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.RemoteAddr = ip + ":4000"
		r.Header.Set("X-Forwarded-For", "203.0.113.12")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Request-ID", "untrusted")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		id := w.Header().Get("X-Request-ID")
		if len(id) != 32 || w.Header().Get("X-API-Version") != "1" || w.Code != want {
			t.Fatalf("%s status=%d want=%d header=%v", path, w.Code, want, w.Header())
		}
		if want >= 400 {
			var result map[string]string
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result["error"] == "" || result["request_id"] != id || result["code"] != errorCode(want) {
				t.Fatalf("error response for %s %q", path, w.Body.String())
			}
			if want == 429 && w.Header().Get("Retry-After") == "" {
				t.Fatal("missing retry-after")
			}
		}
		return w.Body.String()
	}
	const peer = "192.0.2.11"
	for _, body := range []string{"null", "[]", "{}{}", "{", "{\"paused\":true,\"Paused\":false}", `{"paused":true,"paus\u0065d":true}`, `{"a":{"k":1,"k":2}}`, `{"a":[{"K":1,"k":2}]}`, `{"x":"` + string([]byte{0xff}) + `"}`} {
		if validObject([]byte(body)) {
			t.Error("accepted invalid object", body)
		}
		request("v1/pause", body, "secret", peer, 400)
	}
	request("v1/pause", strings.Repeat(" ", 128<<10)+"{}", "secret", peer, 413)
	request("v1/pause", `{"paused":true}`, "secret", peer, 200)
	if !strings.Contains(request("state", "", "secret", peer, 200), `"paused":true`) {
		t.Fatal("version did not share state")
	}
	request("v2/state", "", "secret", peer, 404)
	for i := 0; i < 20; i++ {
		request("v1/state", "", "wrong", peer, 401)
	}
	request("state", "", "wrong", peer, 429)
	request("v1/state", "", "secret", "192.0.2.12", 200)
}

func TestRequestLimitsWindow(t *testing.T) {
	l := newRequestLimits()
	instant := time.Unix(3344, 0)
	l.clock = func() time.Time { return instant }
	for i := 0; i < 2; i++ {
		if !l.allow(httptest.NewRecorder(), l.writes, "a", 2, true) {
			t.Fatal("early throttle")
		}
	}
	w := httptest.NewRecorder()
	if l.allow(w, l.writes, "a", 2, true) || w.Code != 429 || w.Header().Get("Retry-After") != "60" {
		t.Fatal("missing throttle")
	}
	if !l.allow(httptest.NewRecorder(), l.writes, "b", 2, true) {
		t.Fatal("cross principal")
	}
	instant = instant.Add(time.Minute)
	if !l.allow(httptest.NewRecorder(), l.writes, "a", 2, true) {
		t.Fatal("didn't reopen")
	}
}
