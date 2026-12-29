package web

import (
	"forgepilot/internal/pilot"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPI(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := Handler(e, "secret")
	for _, tc := range []struct {
		path, body, token, origin string
		status                    int
		has                       string
	}{
		{"/", "", "", "", 200, "ForgePilot"},
		{"/healthz", "", "", "", 200, "\"ok\""},
		{"/readyz", "", "", "", 200, "\"ok\""},
		{"/app.js", "", "", "", 200, `const dashboardPath = "state?view=summary"`},
		{"/app.js", "", "", "", 200, `await resource(dashboardPath,`},
		{"/app.js", "", "", "", 200, `await resource("tasks/"+encodeURIComponent(id)`},
		{"/api/state", "", "", "", 401, "令牌"},
		{"/api/settings", "", "", "", 401, "令牌"},
		{"/api/settings", "", "secret", "", 200, "\"overrides\""},
		{"/api/diagnostics", "{}", "", "", 401, "令牌"},
		{"/api/models", "{}", "", "", 401, "令牌"},
		{"/api/models", "{}", "secret", "", 409, "演示模式"},
		{"/api/models", `{"endpoint":"https://invalid.example.org"}`, "secret", "", 400, "格式"},
		{"/api/diagnostics", "{}", "secret", "", 200, "任务存储"},
		{"/api/settings", `{"revision":"old","values":{"workers":4}}`, "secret", "", 409, "重新加载"},
		{"/api/settings", `{"revision":"old","values":{"workers":4}}`, "secret", "https://bad.example", 403, "跨站"},
		{"/api/config/validate", `{"mode":"live","api_key":"secret"}`, "secret", "", 400, "格式"},
		{"/api/scan", `{"repo":"not/allowed"}`, "secret", "", 409, "仓库"},
		{"/api/batch", `{"ids":["missing"],"action":"cancel"}`, "secret", "", 409, "找不到"},
		{"/api/sync", `{"id":"missing"}`, "secret", "", 409, "同步"},
		{"/api/decide", `{"id":"missing","decision":"approve"}`, "secret", "", 409, "审批"},
		{"/api/state", "", "secret", "", 200, "\"mode\":\"demo\""},
		{"/api/scan", "{}", "secret", "https://bad.example", 403, ""},
		{"/api/scan", `{"source":"duplicate"}`, "secret", "", 200, "新增 1"},
		{"/api/tasks", `{"repo":"demo/checkout","title":"demo"}`, "secret", "", 200, "任务"},
		{"/api/tasks", `{"repo":"demo/checkout","title":"demo"}`, "secret", "", 409, "存在"},
		{"/api/pause", `{"paused":true}`, "secret", "", 200, "调度"},
		{"/api/pause", `{}{}`, "secret", "", 400, ""},
		{"/api/state", "", "secret", "", 200, "\"paused\":true"},
	} {
		method := "GET"
		if tc.body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.has) {
			t.Errorf("%s %d %s", tc.path, w.Code, w.Body.String()[:min(120, w.Body.Len())])
		}
	}
}
