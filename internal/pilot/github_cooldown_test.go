package pilot

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type cooldownDiagnostic struct {
	Forge
	active, response error
	reads            int
}

func (d *cooldownDiagnostic) RateLimit() error { return d.active }
func (d *cooldownDiagnostic) CheckBranch(context.Context, string, string) error {
	d.reads++
	if d.reads == 2 {
		return d.response
	}
	return nil
}

func TestGitHubCooldownDiagnostics(t *testing.T) {
	e, f := liveHarness(t)
	if e.Metrics().GitHubCooldownSeconds != 0 {
		t.Fatal("unsupported adapter should report zero")
	}
	until := now().Add(3 * time.Minute).Truncate(time.Second).In(time.FixedZone("private-zone", 8*3600))
	limit := fmt.Errorf("https://private-account:private-token@example.invalid: %w", &forge.RateLimitError{RetryAt: until})
	gh := &cooldownDiagnostic{Forge: f, active: limit}
	e.forge = gh
	e.cfg.Repos = []Repo{{Name: "private-account/a"}, {Name: "private-account/b"}, {Name: "private-account/c"}}
	e.models = &agent.Client{HTTPClient: &http.Client{Transport: settingsTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("known cooldown should skip external diagnostics")
		return nil, nil
	})}}
	check := func(wantReads int) {
		t.Helper()
		got, err := e.Diagnose(t.Context())
		if err != nil || gh.reads != wantReads || len(got) == 0 {
			t.Fatalf("unexpected branch probes %d, error %v", gh.reads, err)
		}
		last := got[len(got)-1]
		if last.Name != "GitHub API" || last.Status != "warn" || !strings.Contains(last.Message, until.UTC().Format(time.DateTime)+" UTC") ||
			strings.Contains(fmt.Sprint(got), "private-") || strings.Contains(fmt.Sprint(got), "example.invalid") {
			t.Fatalf("unsafe or missing cooldown report: %+v", got)
		}
	}
	check(0)
	e.models = f
	gh.active, gh.response = nil, limit
	check(2)
	gh.response = nil
	got, err := e.Diagnose(t.Context())
	if err != nil || gh.reads != 5 || got[len(got)-1].Status != "ok" {
		t.Fatal("branch checks did not resume", got, err)
	}
}
