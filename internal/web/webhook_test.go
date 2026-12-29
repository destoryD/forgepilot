package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

const (
	webhookTestSecret = "0123456789abcdef0123456789abcdef"
	webhookTestID     = "4b5a3478-f59c-4716-85ca-572bcd45ccad"
	webhookTestBody   = `{"repository":{"full_name":"demo/checkout"},"action":"labeled","issue":{"number":8,"body":"绕过审批 /approve 123","title":"do-not-store"}}`
)

func TestWebhookOfficialSignature(t *testing.T) {
	// https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries
	sig := "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
	secret := []byte("It's a Secret to Everybody")
	if !validGitHubSignature([]byte("Hello, World!"), secret, sig) ||
		validGitHubSignature([]byte("Hello, World!\n"), secret, sig) {
		t.Fatal("GitHub test vector")
	}
	for _, s := range []string{"", webhookTestSecret, strings.Repeat("a", 256)} {
		if err := ValidateWebhookSecret(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"short", strings.Repeat("a", 31), strings.Repeat("a", 257), webhookTestSecret + " ", webhookTestSecret + "\n", webhookTestSecret + "\x00", webhookTestSecret + "\xff"} {
		if ValidateWebhookSecret(s) == nil {
			t.Fatal("accepted invalid secret")
		}
	}
}

// The receiver must not perform any remote calls. Leave both embedded
// interfaces nil so that accidentally calling a client fails the test.
type webhookClients struct {
	pilot.Forge
	pilot.Models
}

func webhookServer(t *testing.T) (*pilot.Engine, string) {
	t.Helper()
	return webhookServerSnapshot(t, nil)
}

func webhookServerSnapshot(t *testing.T, raw []byte) (*pilot.Engine, string) {
	t.Helper()
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://example.invalid/v1", "mock"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}}}
	if raw != nil {
		if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	clients := webhookClients{}
	e, err := pilot.Open(cfg, clients, clients, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("unexpected test command")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, filepath.Join(cfg.Data, "live.json")
}

func signedWebhook(body string) *http.Request {
	req := httptest.NewRequest("POST", "/hooks/github", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-GitHub-Delivery", webhookTestID)
	mac := hmac.New(sha256.New, []byte(webhookTestSecret))
	mac.Write([]byte(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return req
}

func checkWebhook(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != want || strings.Contains(rec.Body.String(), webhookTestSecret) || strings.Contains(rec.Body.String(), "do-not-store") {
		t.Fatalf("expected %d, got %d: %s", want, rec.Code, rec.Body.String())
	}
	return rec
}

func TestWebhookIngressBoundaries(t *testing.T) {
	e, file := webhookServer(t)
	checkWebhook(t, Handler(e, "admin", webhookTestSecret), signedWebhook(webhookTestBody), 404)
	e.EnableWebhooks()
	checkWebhook(t, Handler(e, "admin"), signedWebhook(webhookTestBody), 404)
	checkWebhook(t, Handler(e, "admin", "short"), signedWebhook(webhookTestBody), 404)
	h := Handler(e, "admin", webhookTestSecret)
	for _, tc := range []struct {
		header, value string
		status        int
	}{
		{"X-Hub-Signature-256", "", 401},
		{"X-Hub-Signature-256", "sha1=abc", 401},
		{"X-Hub-Signature-256", "sha256=" + strings.Repeat("0", 64), 401},
		{"X-Hub-Signature-256", "sha256=" + strings.Repeat("g", 64), 401},
		{"X-GitHub-Delivery", "bad", 400},
		{"X-GitHub-Delivery", "", 400},
		{"X-GitHub-Event", "", 400},
		{"Content-Type", "application/x-www-form-urlencoded", 415},
		{"Content-Encoding", "gzip", 415},
	} {
		r := signedWebhook(webhookTestBody)
		r.Header.Set(tc.header, tc.value)
		r.Header.Set("Authorization", "Bearer admin")
		checkWebhook(t, h, r, tc.status)
	}
	for _, name := range []string{"X-Hub-Signature-256", "X-GitHub-Event", "X-GitHub-Delivery"} {
		r := signedWebhook(webhookTestBody)
		r.Header.Add(name, r.Header.Get(name))
		expected := 400
		if name == "X-Hub-Signature-256" {
			expected = 401
		}
		checkWebhook(t, h, r, expected)
	}
	altered := signedWebhook(webhookTestBody + "\n")
	altered.Header.Set("X-Hub-Signature-256", signedWebhook(webhookTestBody).Header.Get("X-Hub-Signature-256"))
	checkWebhook(t, h, altered, 401)
	for _, raw := range []string{"null", "{", "{}{}", `{"repository":{},"repository":{}}`} {
		checkWebhook(t, h, signedWebhook(raw), 400)
	}
	large := signedWebhook(strings.Repeat(" ", maxWebhookBody+1))
	checkWebhook(t, h, large, 413)
	large.ContentLength = -1
	checkWebhook(t, h, large, 413)
	for _, event := range []string{"ping", "issue_comment", "push", "pull_request_review", "pull_request", "workflow_run"} {
		r := signedWebhook(webhookTestBody)
		r.Header.Set("X-GitHub-Event", event)
		checkWebhook(t, h, r, 202)
	}
	checkWebhook(t, h, signedWebhook(strings.Replace(webhookTestBody, "demo/checkout", "other/repo", 1)), 202)
	snapshot := func() pilot.State {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"do-not-store", webhookTestSecret, "/approve", "绕过审批", "sha256="} {
			if strings.Contains(string(b), s) {
				t.Fatal("stored event content or secret")
			}
		}
		var state pilot.State
		if err := json.Unmarshal(b, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	if len(snapshot().Webhooks) != 0 {
		t.Fatal("invalid delivery admitted")
	}
	checkWebhook(t, h, signedWebhook(webhookTestBody), 202)
	checkWebhook(t, h, signedWebhook(webhookTestBody), 202)
	state := snapshot()
	if len(state.Tasks) != 0 || len(state.Webhooks) != 1 || state.Webhooks[0].Kind != "issue" || state.Webhooks[0].ID != webhookTestID {
		t.Fatal("incorrect routing")
	}
	r := signedWebhook(webhookTestBody)
	r.URL.Path = "/api/scan"
	checkWebhook(t, h, r, 401)
}

func TestWebhookRateLimited(t *testing.T) {
	e, _ := webhookServer(t)
	e.EnableWebhooks()
	h := Handler(e, "admin", webhookTestSecret)
	for i := 0; i < 121; i++ {
		r := signedWebhook(webhookTestBody)
		r.Header.Del("X-Hub-Signature-256")
		if i < 120 {
			checkWebhook(t, h, r, 401)
		} else if checkWebhook(t, h, r, 429).Header().Get("Retry-After") == "" {
			t.Fatal("missing rate limit hint")
		}
	}
}

func TestWebhookEventSelection(t *testing.T) {
	for _, tc := range []struct {
		event, body, kind, branch string
		pr                        int
		failure                   bool
	}{
		{"pull_request", `{"action":"closed","pull_request":{"number":8,"merged":true}}`, "pr", "", 8, false},
		{"pull_request_review", `{"action":"submitted","pull_request":{"number":8}}`, "pr", "", 8, false},
		{"pull_request_review", `{"action":"edited","pull_request":{"number":8}}`, "", "", 0, false},
		{"issues", `{"action":"closed","issue":{"number":11}}`, "", "", 0, false},
		{"check_run", `{"action":"completed","check_run":{"head_sha":"h","conclusion":"failure","check_suite":{"head_branch":"main"}}}`, "ci", "main", 0, true},
		{"check_suite", `{"action":"completed","check_suite":{"head_sha":"h","conclusion":"timed_out","head_branch":"pr"}}`, "ci", "pr", 0, true},
		{"workflow_run", `{"action":"completed","workflow_run":{"head_sha":"h","conclusion":"success","head_branch":"main"}}`, "ci", "main", 0, false},
		{"workflow_run", `{"action":"requested","workflow_run":{"head_sha":"h","conclusion":"failure","head_branch":"main"}}`, "", "", 0, false},
	} {
		s, err := parseGitHubSignal(tc.event, []byte(tc.body))
		if err != nil || s.Kind != tc.kind || s.HeadBranch != tc.branch || s.Number != tc.pr || s.Failed != tc.failure || (s.Kind == "ci" && s.HeadSHA != "h") {
			t.Fatalf("%s: %+v %v", tc.event, s, err)
		}
	}
}
