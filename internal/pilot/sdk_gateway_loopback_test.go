//go:build sdkloopback

package pilot

import (
	"bytes"
	"context"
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
	t.Run("workflow", func(t *testing.T) {
		runSDKWorkflow(t, base, key, aliases, pinned)
	})
}

// Exercise the persisted scheduler path as well as isolated client calls.
// The repository, test command and publication destination are all local fixtures.
func runSDKWorkflow(t *testing.T, base, key string, aliases map[string]string, pinned bool) {
	old, repo := liveHarness(t)
	cfg := old.defaults
	cfg.Data, cfg.Approval = t.TempDir(), true
	cfg.Protocol, cfg.Endpoint = agent.ProtocolAgentSDK, base
	cfg.Model, cfg.Reviewer = aliases["claude"], aliases["gemini"]
	profile := func(model string) agent.Profile {
		return agent.Profile{Model: model, MaxTokens: 1536, InputPrice: 2, OutputPrice: 5, CacheReadPrice: .5, CacheWritePrice: 4}
	}
	cfg.Team = &AgentTeam{Main: profile(cfg.Model), Reviewer: profile(cfg.Reviewer),
		Planner: OptionalAgent{Enabled: true, Profile: profile(aliases["oa"])}}
	roles := []struct {
		stage, role, alias      string
		read, write             int
		readUSD, writeUSD, cost float64
	}{
		{"plan", "planner", "oa", 18, 0, .000009, 0, .000109},
		{"code", "main", "claude", 2, 3, .000001, .000012, .000139},
		{"review", "reviewer", "gemini", 0, 0, 0, 0, .000136},
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	var posts, catalogs, checks int
	wantCatalogs := 0
	if pinned {
		wantCatalogs = 1
	}
	wire := settingsTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			return nil, errors.New("unexpected workflow credential")
		}
		switch {
		case r.Method == "GET" && r.URL.String() == base+"/models":
			catalogs++
		case r.Method == "POST" && r.URL.String() == base+"/runs":
			if posts >= len(roles) || r.GetBody == nil {
				return nil, errors.New("unexpected workflow generation")
			}
			want := roles[posts]
			posts++
			body, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			defer body.Close()
			var run struct {
				Model, Input string
				Limit        int `json:"max_output_tokens"`
			}
			var input struct {
				Advice  string
				Files   map[string]string `json:"file_excerpts"`
				Changes []struct{ Path, Before, After string }
			}
			if json.NewDecoder(body).Decode(&run) != nil || run.Model != aliases[want.alias] || run.Limit != 1536 ||
				json.Unmarshal([]byte(run.Input), &input) != nil {
				return nil, errors.New("unexpected workflow model, output limit or input for " + want.role)
			}
			if want.stage == "review" {
				if checks != 1 || len(input.Changes) != 1 || input.Changes[0].Path != "src/y" ||
					input.Changes[0].Before != "old" || input.Changes[0].After != "new" {
					return nil, errors.New("reviewer did not receive the tested change")
				}
			} else if checks != 0 || input.Files["src/y"] != "old" || len(input.Changes) != 0 ||
				want.stage == "code" && !strings.Contains(input.Advice, "verify-y-transition") {
				return nil, errors.New("missing workflow source or advice for " + want.role)
			}
		default:
			return nil, errors.New("unexpected workflow destination")
		}
		return transport.RoundTrip(r)
	})
	client := &agent.Client{APIKey: key, HTTPClient: &http.Client{Transport: wire, Timeout: 10 * time.Second}}
	open := func() *Engine {
		e, err := Open(cfg, repo, client, func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
			checks++
			return old.test(ctx, image, cmd, files)
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
	// Keep the daily ledger stable if the loopback run spans UTC midnight.
	e.db.Day = now().AddDate(0, 0, 1).Format(time.DateOnly)
	if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
		t.Fatal("scan", n, err)
	}
	sub, job, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("task not claimed")
	}
	checkCallSpend(t, .710272, e.reserved)
	e.work(t.Context(), sub, job)
	ready := e.find(job.ID)
	approval, journal := ready.ApprovalID, ready.JournalDigest
	_, viewer, err := e.MintForRepos("meter reader", "viewer", 1, []string{job.Repo})
	if err != nil {
		t.Fatal(err)
	}
	check := func(e *Engine) {
		t.Helper()
		task := e.find(job.ID)
		pub := e.db.Pending[job.ID]
		if task.Status != "awaiting_approval" || approval == "" || task.ApprovalID != approval ||
			task.Summary != "Update y" || task.JournalDigest != journal || digest(pub) != journal ||
			pub.Original["src/y"] != "old" || pub.Changes["src/y"] != "new" || len(repo.publications) != 0 || e.step(t.Context()) {
			t.Fatal("approval gate", task.Status, task.Error)
		}
		if posts != 3 || checks != 1 || catalogs != wantCatalogs || len(e.db.Inflight) != 0 || e.reserved != 0 || len(task.Calls) != 3 {
			t.Fatalf("posts=%d tests=%d catalogs=%d inflight=%d reserved=%f calls=%d", posts, checks, catalogs, len(e.db.Inflight), e.reserved, len(task.Calls))
		}
		for i, want := range roles {
			c := task.Calls[i]
			u := agent.Usage{Input: 43, Output: 10, CacheRead: want.read, CacheWrite: want.write}
			if c.Stage != want.stage || c.Model != aliases[want.alias] || c.Status != "ok" || c.Estimated || c.Usage != u {
				t.Fatalf("%s call %d has incorrect stage or usage", want.role, i)
			}
			checkCallSpend(t, want.readUSD, c.CacheReadUSD)
			checkCallSpend(t, want.writeUSD, c.CacheWriteUSD)
			checkCallSpend(t, want.cost, c.Cost, e.db.RoleSpend[want.role])
		}
		attempts := e.db.History[job.ID]
		if len(attempts) != 1 || attempts[0].Calls != 3 || attempts[0].Decision != "" || attempts[0].Review == "" {
			t.Fatal("missing approval history")
		}
		checkCallSpend(t, .000384, task.Cost, e.db.Spent, e.db.RepoSpend[task.Repo], attempts[0].Cost)
		h := readTokenHistory(t, e, viewer)
		if h.Partial || h.Planning || len(h.Rows) != 1 {
			t.Fatal("unexpected scoped token history", h)
		}
		row := h.Rows[0]
		if row.Repo != job.Repo || row.Kind != "task" || row.Calls != 3 || row.Input != 129 || row.Output != 30 ||
			row.Read != 20 || row.Write != 3 || row.Coverage.Known != 3 || row.Coverage.Reported != 2 {
			t.Fatal("incorrect task usage", row)
		}
		checkCallSpend(t, .000384, row.Cost)
		if bytes.Contains(callSnapshot(t, e), []byte(key)) {
			t.Fatal("credential persisted")
		}
	}
	check(e)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	check(e)
	if err := e.DecideWithOverlap(viewer, job.ID, approval, "approve", "", OverlapConfirmation{}); err == nil || !strings.Contains(err.Error(), "审批权限") {
		t.Fatal("expected a permission denial for the usage reader", err)
	}
	check(e)
	if err := e.RevokeToken(viewer.ID); err != nil {
		t.Fatal(err)
	}
	if v, err := e.TokenHistoryView(viewer, ""); !errors.Is(err, ErrAccountCredentials) || v.Body != nil {
		t.Fatal("revoked reader retained access to history")
	}
	if err := e.Decide(job.ID, approval, "approve", ""); err != nil || !e.step(t.Context()) ||
		len(repo.publications) != 1 || digest(repo.publications[0]) != journal || len(e.db.Pending) != 0 ||
		posts != 3 || checks != 1 || e.find(job.ID).Status != "pr_open" {
		t.Fatal("local publication after approval", err)
	}
	checkCallSpend(t, .000384, e.db.Spent)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	if e.step(t.Context()) || len(repo.publications) != 1 || len(e.db.Pending) != 0 || e.find(job.ID).Status != "pr_open" ||
		posts != 3 || checks != 1 || catalogs != wantCatalogs {
		t.Fatal("approved publication was lost or replayed on restart")
	}
	checkCallSpend(t, .000384, e.db.Spent)
	t.Log("three SDK roles, 159 tokens, 0.000384 USD, scoped viewer, restart and one approved local publication verified")
}
