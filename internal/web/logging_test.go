package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
)

func TestHTTPTracePrivacyAndAuthorization(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const admin = "private-admin"
	viewer, _, err := e.MintToken("private-viewer", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	logger, err := observability.New(observability.Control, "json", "debug", &out)
	if err != nil {
		t.Fatal(err)
	}
	h := loggedHandler(logger, e, admin)
	for _, tc := range []struct {
		method, path, credential, body, route string
		code                                  int
	}{
		{"GET", "/api/state?private=private", "private-wrong", "", "/api/state", 401},
		{"GET", "/api/v1/settings", viewer, "", "/api/settings", 403},
		{"GET", "/api/v1/tasks/private-id?token=private", viewer, "", "/api/tasks/{id}", 403},
		{"GET", "/api/v1/tasks/0123456789abcdef", viewer, "", "/api/tasks/{id}", 404},
		{"POST", "/api/tasks/private-id/private-action", viewer, "{}", "/api/tasks/{id}/{action}", 403},
		{"POST", "/api/v1/goals/queue?private=private", viewer, `{"revision":"private"}`, "/api/goals/queue", 403},
		{"POST", "/api/goals/queue", admin, `{"goal_id":"private","ids":["private"]}`, "/api/goals/queue", 400},
		{"POST", "/api/v1/goals/plan/replay?private=private", viewer, `{"idempotency_key":"private"}`, "/api/goals/plan/replay", 403},
		{"POST", "/api/goals/plan/replay", admin, `{"repo":"demo/checkout","title":"private","idempotency_key":"private-lookup-key"}`, "/api/goals/plan/replay", 404},
		{"POST", "/api/tasks", admin, `{"repo":"demo/checkout","title":"private title","description":"private code"}`, "/api/tasks", 200},
		{"GET", "/api/state?view=report", viewer, "", "/api/state", 200},
		{"GET", "/api/v1/tokens/history?private=private", viewer, "", "/api/tokens/history", 400},
		{"GET", "/api/private/missing", admin, "", "unmatched", 404},
		{"GET", "/private/missing", "", "", "static", 404},
		{"GET", "/healthz", "", "", "/healthz", 200},
		{"HEAD", "/api/events", viewer, "", "/api/events", 200},
	} {
		out.Reset()
		r := httptest.NewRequest(tc.method, "http://private-host"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.credential)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Request-ID", "private-spoof")
		r.Header.Set("User-Agent", "private-agent")
		r.Header.Set("Referer", "https://private-origin/")
		r.Pattern = "private-pattern"
		r.RemoteAddr = "192.0.2.66:999"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("%s response %d, expected %d", tc.route, w.Code, tc.code)
		}
		var row struct {
			ID                            string `json:"request_id"`
			Duration                      *int64 `json:"duration_ms"`
			Route, Method, Service, Level string
			Status                        int
		}
		if err := json.Unmarshal(out.Bytes(), &row); err != nil {
			t.Fatal("invalid trace")
		}
		if row.Route != tc.route || row.Status != w.Code || row.Duration == nil || *row.Duration < 0 || row.Method != tc.method ||
			row.Service != "control" || row.ID != w.Header().Get("X-Request-ID") || len(row.ID) != 32 || (row.Status >= 400 && row.Level != "WARN") {
			t.Fatalf("wrong trace for %s", tc.route)
		}
		if strings.HasPrefix(tc.path, "/api/") && w.Code >= 400 {
			var result struct {
				ID string `json:"request_id"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.ID != row.ID {
				t.Fatal("API response not correlated")
			}
		}
		for _, secret := range []string{"private", viewer, "demo/checkout", "192.0.2.66", "Bearer", "?", "http://", "https://"} {
			if strings.Contains(out.String(), secret) {
				t.Fatal("trace echoed sensitive field")
			}
		}
	}
}

type cancelOnFlush struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (s cancelOnFlush) Flush() { s.ResponseRecorder.Flush(); s.cancel() }

func TestTraceFinishesAfterEventStream(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	logger, err := observability.New(observability.Control, "json", "info", &out)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/events", nil)
	request.Header.Set("Authorization", "Bearer example")
	stream := cancelOnFlush{httptest.NewRecorder(), func() {
		if out.Len() != 0 {
			t.Fatal("logged a stream before completion")
		}
		cancel()
	}}
	loggedHandler(logger, e, "example").ServeHTTP(stream, request)
	if !stream.Flushed || !strings.Contains(stream.Body.String(), "event: state") || !strings.Contains(out.String(), `"route":"/api/events"`) ||
		!strings.Contains(out.String(), `"status":200`) || strings.Contains(out.String(), "event: state") || bytes.Count(out.Bytes(), []byte("\n")) != 1 {
		t.Fatal("unexpected SSE trace")
	}
}

var _ http.Flusher = cancelOnFlush{}
