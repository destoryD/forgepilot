//go:build sdkloopback

package pilot

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Run only via gateway/loopback.py against the local Starlette
// fixture. No ambient credentials, HTTP proxy, external origin or redirects.
func TestSDKGatewayLoopback(t *testing.T) {
	base := strings.TrimSuffix(os.Getenv("FORGEPILOT_SDK_TEST_URL"), "/")
	m := regexp.MustCompile(`^http://127\.0\.0\.1:([1-9][0-9]{0,4})$`).FindStringSubmatch(base)
	if m == nil {
		t.Fatal("FORGEPILOT_SDK_TEST_URL must be http://127.0.0.1:PORT")
	}
	if port, _ := strconv.Atoi(m[1]); port > 65535 {
		t.Fatal("invalid loopback port")
	}
	const key = "offline-gateway-test-key"
	const path = "src/count.go"
	const before = "package count\n\nfunc Next(n int) int { return n }\n"
	const after = "package count\n\nfunc Next(n int) int { return n + 1 }\n"
	task := agent.Task{Title: "Correct the next counter", Description: "Next should return its argument plus one.",
		Allowed: []string{"src/"}, Files: map[string]string{path: before, ".env": "private-fixture-value"}}
	proposal := agent.Proposal{Summary: "Increment the counter.", Changes: map[string]string{path: after}}
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	var sent []string
	var alias string
	var lastStatus int
	wire := settingsTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "http" || r.URL.Host != "127.0.0.1:"+m[1] || r.URL.User != nil || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer "+key {
			return nil, errors.New("unexpected request destination or authentication")
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/models" && len(sent) == 0:
			sent = append(sent, "models")
		case r.Method == "POST" && r.URL.Path == "/runs" && r.GetBody != nil:
			copyBody, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			defer copyBody.Close()
			var run struct{ Model, Instructions, Input string }
			var input struct {
				Title, Description string
				Changes            []struct{ Path, Before, After string }
			}
			if json.NewDecoder(copyBody).Decode(&run) != nil || run.Model != alias ||
				!strings.HasPrefix(run.Instructions, "You are an independent code reviewer.") ||
				strings.Contains(run.Input, "private-fixture-value") || json.Unmarshal([]byte(run.Input), &input) != nil ||
				input.Title != task.Title || input.Description != task.Description || len(input.Changes) != 1 ||
				input.Changes[0].Path != path || input.Changes[0].Before != before || input.Changes[0].After != after {
				return nil, errors.New("bad ForgePilot reviewer request")
			}
			sent = append(sent, alias)
		default:
			return nil, errors.New("unexpected SDK method or endpoint")
		}
		resp, err := tr.RoundTrip(r)
		if resp != nil {
			lastStatus = resp.StatusCode
		}
		return resp, err
	})
	c := &agent.Client{BaseURL: base, Protocol: agent.ProtocolAgentSDK, APIKey: key, Model: "unused-writer",
		HTTPClient: &http.Client{Transport: wire, Timeout: 10 * time.Second}}
	pinned := os.Getenv("FORGEPILOT_SDK_TEST_PINNED") == "1"
	catalog, err := c.InspectCatalog(t.Context())
	if err != nil || !catalog.Supported || catalog.Limited || catalog.KeyNumber != 1 ||
		len(catalog.IDs) != 3 {
		t.Fatalf("GET /models: catalog=%+v err=%v", catalog, err)
	}
	aliases := map[string]string{}
	for i, name := range []string{"claude", "gemini", "oa"} {
		id := catalog.IDs[i]
		if (!pinned && id != name) || (pinned && (!agent.BoundSDKAlias(id) || !strings.HasPrefix(id, name+"@"))) {
			t.Fatalf("unexpected deployment ID %q", id)
		}
		aliases[name] = id
		if catalog.OutputLimits[id] != 1536 {
			t.Fatal("missing alias output limit", id)
		}
	}
	t.Logf("GET /models aliases=%v", catalog.IDs)
	expected := []string{"models"}
	reviewer := func(model string) role {
		return role{name: "审查", stage: "review", profile: agent.Profile{Model: model,
			InputPrice: 2, OutputPrice: 5, CacheReadPrice: .5, CacheWritePrice: 4}}
	}
	for _, name := range []string{"oa", "claude", "gemini"} {
		alias = aliases[name]
		r := reviewer(alias)
		c.ReviewModel, c.Options = alias, r.profile
		c.Options.MaxTokens = 1537
		rejected, err := c.Review(t.Context(), task, proposal)
		if agent.SDKRejection(err) != agent.ErrSDKRejected || agent.IsTransient(err) || rejected != (agent.Review{}) {
			t.Fatal("over-limit request was not rejected before generation", rejected, err)
		}
		expected = append(expected, alias)
		c.Options = r.profile
		got, err := c.Review(t.Context(), task, proposal)
		want := agent.Usage{Input: 43, Output: 10, CacheRead: 2}
		total, write := .000133, 0.0 // 41 ordinary inputs, 2 reads, 10 outputs
		if name == "claude" {
			want.CacheWrite = 3
			total, write = .000139, .000012 // 38 ordinary inputs, 2 reads, 3 writes, 10 outputs
		}
		if err != nil || !got.Approved || got.Feedback != "ok" || got.Usage != want {
			t.Fatalf("%s review approved=%v usage=%+v err=%v", alias, got.Approved, got.Usage, err)
		}
		cost, cacheRead, cacheWrite := r.charges(got.Usage)
		if math.Abs(cost-total) > 1e-12 || math.Abs(cacheRead-.000001) > 1e-12 || math.Abs(cacheWrite-write) > 1e-12 {
			t.Fatalf("%s cost=%.9f read=%.9f write=%.9f", alias, cost, cacheRead, cacheWrite)
		}
		t.Logf("POST /runs alias=%s approved=true input=%d output=%d cache_read=%d cache_write=%d cost_usd=%.6f read_usd=%.6f write_usd=%.6f",
			alias, got.Usage.Input, got.Usage.Output, got.Usage.CacheRead, got.Usage.CacheWrite, cost, cacheRead, cacheWrite)
		invalid, err := c.Review(t.Context(), task, proposal)
		if !errors.Is(err, agent.ErrInvalidReview) || invalid != (agent.Review{Usage: want}) {
			t.Fatalf("%s invalid review returned a decision or lost usage: %v", alias, err)
		}
		t.Logf("POST /runs alias=%s missing verdict stopped with recorded usage", alias)
		uncertain, err := c.Review(t.Context(), task, proposal)
		if !agent.UncertainResult(err) || agent.IsTransient(err) || agent.IsAuthError(err) ||
			uncertain != (agent.Review{Usage: want}) || strings.Contains(err.Error(), "private-upstream") {
			t.Fatalf("%s metered upstream error returned a verdict or lost usage: %+v, %v", alias, uncertain, err)
		}
		checkCallSpend(t, total, r.cost(uncertain.Usage))
		expected = append(expected, alias, alias, alias)
		t.Logf("POST /runs alias=%s metered upstream error stopped without automatic replay", alias)
		oversized, err := c.Review(t.Context(), task, proposal)
		expected = append(expected, alias)
		if lastStatus != http.StatusOK || !errors.Is(err, agent.ErrSDKRunFailed) || agent.IsTransient(err) ||
			agent.UncertainResult(err) || oversized != (agent.Review{Usage: want}) || !slices.Equal(sent, expected) {
			t.Fatalf("%s oversized receipt: HTTP %d usage=%+v approved=%v sent=%v err=%v",
				alias, lastStatus, oversized.Usage, oversized.Approved, sent, err)
		}
		checkCallSpend(t, total, r.cost(oversized.Usage))
		t.Logf("POST /runs alias=%s oversized receipt failed with original usage and no replay", alias)

		// Flat Chat cache hits are a subset of the input. Null cache
		// counters on the other adapters leave the entire input ordinary.
		cached, err := c.Review(t.Context(), task, proposal)
		expected = append(expected, alias)
		want = agent.Usage{Input: 43, Output: 10}
		wantCost, wantRead := .000136, 0.0
		if name == "oa" {
			want.CacheRead = 18
			wantCost, wantRead = .000109, .000009
		}
		if err != nil || !cached.Approved || cached.Feedback != "ok" || cached.Usage != want ||
			cached.Usage.CacheReported() != (name == "oa") || !slices.Equal(sent, expected) {
			t.Fatalf("%s incorrect cache read or dispatch count: %+v %v", alias, cached.Usage, err)
		}
		cost, cacheRead, cacheWrite = r.charges(cached.Usage)
		checkCallSpend(t, wantCost, cost)
		checkCallSpend(t, wantRead, cacheRead)
		checkCallSpend(t, 0, cacheWrite)
		t.Logf("POST /runs alias=%s verified cache presence=%v read=%d cost_usd=%.6f", alias,
			cached.Usage.CacheReported(), cached.Usage.CacheRead, cost)
	}
	// A null prompt_tokens_details leaves all 43 input tokens billable at
	// the ordinary price. Even a valid-looking approval is unusable on 429.
	alias = aliases["oa"]
	r := reviewer(alias)
	c.ReviewModel, c.Options = alias, r.profile
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		got, err := c.Review(t.Context(), task, proposal)
		expected = append(expected, alias)
		if !slices.Equal(sent, expected) {
			t.Fatalf("%s upstream %d: unexpected SDK dispatches %v", alias, status, sent)
		}
		u := got.Usage
		if u != (agent.Usage{Input: 43, Output: 10}) || u.CacheReported() {
			t.Fatalf("%s upstream %d: lost totals or invented cache counters: %+v", alias, status, u)
		}
		if status == http.StatusOK {
			if err != nil || !got.Approved || got.Feedback != "ok" {
				t.Fatalf("%s null cache details lost a valid decision: %+v, %v", alias, got, err)
			}
		} else if !agent.UncertainResult(err) || agent.IsTransient(err) || agent.IsAuthError(err) ||
			got.Approved || got.Feedback != "" || strings.Contains(err.Error(), "private-upstream") {
			t.Fatalf("%s metered 429 with null cache details returned output or allowed a retry: %+v, %v", alias, got, err)
		}
		cost, read, write := r.charges(u)
		checkCallSpend(t, .000136, cost)
		checkCallSpend(t, 0, read, write)
		t.Logf("POST /runs alias=%s upstream=%d approved=%v tokens=%d cache_reported=false cost_usd=%.6f",
			alias, status, got.Approved, u.Input+u.Output, cost)
	}
	if pinned {
		for _, missing := range []string{"oa", "oa@" + strings.Repeat("f", 64)} {
			alias, c.ReviewModel, c.Options.Model = missing, missing, missing
			got, err := c.Review(t.Context(), task, proposal)
			if !errors.Is(err, agent.ErrSDKBindingMismatch) || got.Approved || got.Usage != (agent.Usage{}) {
				t.Fatal("stale binding reached the upstream", got, err)
			}
			expected = append(expected, missing)
		}
		t.Log("bare and stale IDs rejected before SDK dispatch")
	}
	if !slices.Equal(sent, expected) {
		t.Fatal("unexpected request sequence", sent)
	}
}
