package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestDeploymentSandboxSlots(t *testing.T) {
	c := fixture("local:1")
	c.Workers = 3
	for _, tc := range []struct {
		sandbox *agent.Sandbox
		want    int
	}{
		{nil, 3}, {&agent.Sandbox{CPU: 1}, 3},
		{&agent.Sandbox{Slots: 1}, 1}, {&agent.Sandbox{Slots: 5}, 5},
	} {
		c.Sandbox = tc.sandbox
		s := newService(c)
		if got := cap(s.slots); got != tc.want {
			t.Fatalf("sandbox %+v: capacity %d, want %d", tc.sandbox, got, tc.want)
		}
	}
}

func TestRunnerBindsDeploymentLimits(t *testing.T) {
	c := fixture("local:1")
	// Bypass Serve's upfront validation to observe which Test receiver the
	// runner bound without contacting Docker. An invalid limit fails first.
	c.Sandbox = &agent.Sandbox{CPU: -1}
	s := newService(c)
	c.Sandbox.CPU = 1
	if _, err := s.test(context.Background(), c.Repos[0].Image, c.Repos[0].Command, nil); err == nil || !strings.Contains(err.Error(), "sandbox.cpu") {
		t.Fatalf("runner did not use its original limits: %v", err)
	}
}

func TestJobCannotOverrideSandbox(t *testing.T) {
	c := fixture("local:1")
	c.Sandbox = &agent.Sandbox{Slots: 2, CPU: 0.5}
	s := newService(c)
	if cap(s.slots) != 2 {
		t.Fatalf("unexpected runner slots: %d", cap(s.slots))
	}
	calls := 0
	s.test = func(context.Context, string, []string, map[string]string) (string, error) {
		calls++
		return "ok", nil
	}
	post := func(extra string, want int) {
		t.Helper()
		body := `{"image":"local:1","command":["sh","check.sh"],"files":{"check.sh":"true"}` + extra + "}"
		req := httptest.NewRequest(http.MethodPost, "/v1/test", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("POST %s: got %d, want %d", body, w.Code, want)
		}
	}
	post(`,"sandbox":{"cpu":16,"slots":64}`, http.StatusBadRequest)
	post(`,"memory_mib":32768`, http.StatusBadRequest)
	s.slots <- struct{}{}
	post("", http.StatusOK)
	s.slots <- struct{}{}
	post("", http.StatusTooManyRequests)
	if calls != 1 {
		t.Errorf("executed %d jobs, want one", calls)
	}
}
