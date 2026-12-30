package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
	"forgepilot/internal/testhttp"
)

func TestAllowanceHTTPGitHubCooldown(t *testing.T) {
	const repo = "private-org/first"
	reset := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Second)
	want := reset.Format(time.RFC3339Nano)
	var reads atomic.Int32
	gh := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) != 1 || r.Method != "GET" || r.URL.Path != "/repos/"+repo+"/issues" {
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		// An exhausted primary bucket outlasts this shorter retry hint.
		w.Header().Set("Retry-After", "1")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"message":"private-body"}`)
	})
	old := http.DefaultTransport
	http.DefaultTransport = gh.Client.Transport
	defer func() { http.DefaultTransport = old }()

	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "private-model", "https://private-model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: repo, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
	client := &forge.Client{BaseURL: gh.URL, Token: "private-token"}
	e, err := pilot.Open(cfg, client, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("unexpected sandbox execution")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	if readAllowance(t, h, fixtureRoot, "allowance").QueueStatus != "checked" {
		t.Fatal("unexpected initial queue gate")
	}
	// Trigger the real client's cooldown via the application's read-only scan.
	postScanPreview(t, h, fixtureRoot, "v1/scan/preview", `{"repo":"private-org/first","source":"issue"}`, 429)
	paths := []string{"allowance", "v1/allowance"}
	check := func(gate string) {
		t.Helper()
		tag, _ := e.Changes()
		for _, path := range paths {
			raw := accountHTTP(t, h, fixtureRoot, path, "", 200)
			var got struct {
				QueueStatus   string `json:"queue_status"`
				GitHubRetryAt string `json:"github_retry_at"`
			}
			if json.Unmarshal([]byte(raw), &got) != nil || got.QueueStatus != gate || got.GitHubRetryAt != want {
				t.Fatalf("%s: got %+v, want %s and UTC deadline %s", path, got, gate, want)
			}
			if strings.Contains(raw, "private-") || strings.Contains(raw, gh.URL) {
				t.Fatal("allowance leaked private GitHub or deployment data")
			}
		}
		if after, _ := e.Changes(); tag != after {
			t.Fatal("allowance read changed state")
		}
	}
	check("github")
	accountHTTP(t, h, fixtureRoot, "pause", `{"paused":true}`, 200)
	check("paused")
	for _, role := range []string{"", "operator", "approver", "viewer"} {
		token, status := "", http.StatusUnauthorized
		if role != "" {
			token, _, err = e.MintForRepos(role, role, 1, []string{repo})
			if err != nil {
				t.Fatal(err)
			}
			status = http.StatusForbidden
		}
		for _, path := range paths {
			raw := accountHTTP(t, h, token, path, "", status)
			if strings.Contains(raw, "github_retry_at") || strings.Contains(raw, want) {
				t.Fatalf("%s: exposed cooldown to %q", path, role)
			}
		}
	}
	accountHTTP(t, h, fixtureRoot, "v1/pause", `{"paused":false}`, 200)
	check("github")
	if reads.Load() != 1 {
		t.Fatalf("expected only the initiating scan, got %d GitHub requests", reads.Load())
	}
}
