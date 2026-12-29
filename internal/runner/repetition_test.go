package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"forgepilot/internal/agent"
)

func TestRepeatedFailureSidecarSignal(t *testing.T) {
	c := fixture("test:v1")
	repo := c.Repos[0]
	s := newService(c)
	cl := NewClient("unused")
	cl.http.Transport = direct{s}
	call := func() error {
		_, err := cl.Test(t.Context(), repo.Image, repo.Command, map[string]string{"check.sh": "fixture"})
		return err
	}
	for _, tc := range []struct {
		err    error
		failed bool
	}{
		{fmt.Errorf("%w: exit status 1", agent.ErrTestFailed), true},
		{errors.New("Docker test failed"), false},
		{context.DeadlineExceeded, false},
		{errors.Join(context.Canceled, agent.ErrTestFailed), false},
	} {
		s.test = func(context.Context, string, []string, map[string]string) (string, error) {
			return "untrusted text Docker test failed", tc.err
		}
		if err := call(); err == nil || errors.Is(err, agent.ErrTestFailed) != tc.failed {
			t.Fatal("wrong signal", tc.err, err)
		}
	}
	for _, code := range []int{200, 422} {
		cl.http.Transport = direct{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			if code == 422 {
				_, _ = w.Write([]byte(`{"passed":false,"output":"old runner"}`))
			} else {
				_, _ = w.Write([]byte(`{"passed":true,"command_failed":true}`))
			}
		})}
		if err := call(); err == nil || errors.Is(err, agent.ErrTestFailed) {
			t.Fatal("ambiguous or legacy outcome counted")
		}
	}
}
