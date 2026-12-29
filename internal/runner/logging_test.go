package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/observability"
)

func TestRunnerTraceRedactsJobAndResult(t *testing.T) {
	var out bytes.Buffer
	logger, err := observability.New(observability.Runner, "json", "debug", &out)
	if err != nil {
		t.Fatal(err)
	}
	svc := newService(fixture("private-image:v1"))
	svc.check = func(context.Context) error { return errors.New("private-daemon") }
	svc.test = func(context.Context, string, []string, map[string]string) (string, error) {
		return "private-output", errors.New("private-error")
	}
	h := logger.Runner(svc)
	const body = `{"image":"private-image:v1","command":["sh","check.sh"],"files":{"private.sh":"private-source"}}`
	for _, tc := range []struct {
		method, path, route, body string
		status                    int
	}{
		{"GET", "/healthz", "/healthz", "", 503},
		{"POST", "/v1/test?password=private", "/v1/test", body, 422},
		{"POST", "/v1/test", "/v1/test", strings.Replace(body, "private-image", "private-other", 1), 403},
		{"POST", "/private", "unmatched", body, 404},
	} {
		out.Reset()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", "private-spoof")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var row struct {
			ID             string `json:"request_id"`
			Service, Route string
			Status         int
		}
		if w.Code != tc.status || json.Unmarshal(out.Bytes(), &row) != nil || row.Service != "runner" || row.Route != tc.route ||
			len(row.ID) != 32 || row.ID != w.Header().Get("X-Request-ID") || row.Status != w.Code {
			t.Fatalf("incorrect trace for %s: %d", tc.route, w.Code)
		}
		if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "check.sh") || strings.Contains(out.String(), "example/app") {
			t.Fatal("trace exposed runner content")
		}
	}
}
