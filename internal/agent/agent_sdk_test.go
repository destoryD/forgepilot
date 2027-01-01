package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const sdkTestUsage = `"usage":{"input_tokens":20,"output_tokens":8,"cache_read_tokens":4,"cache_write_tokens":3}`

func sdkTestCompletion(content string) string {
	raw, _ := json.Marshal(content)
	return fmt.Sprintf(`{"status":"completed","output":%s,%s}`, raw, sdkTestUsage)
}

func sdkTestClient(handler http.HandlerFunc) *Client {
	return &Client{Protocol: ProtocolAgentSDK, BaseURL: "https://sdk.invalid/gateway/v1", Model: "writer_1.0", ReviewModel: "review-2", APIKey: fixtureKey,
		HTTPClient: &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
			if r.Body != nil {
				defer r.Body.Close()
			}
			w := httptest.NewRecorder()
			handler(w, r)
			return w.Result(), nil
		})}}
}

func TestAgentSDKContract(t *testing.T) {
	answers := []string{`{"advice":"change x"}`, `{"summary":"update x","edits":[{"path":"a.go","before":"x","after":"y"}]}`, `{"approved":false,"feedback":"add a test"}`, goalReply}
	var sends int
	c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r, "openai")
		if r.URL.Host != "sdk.invalid" || r.URL.RawQuery != "" {
			t.Fatal("unexpected destination")
		}
		if r.Method == "GET" {
			if r.URL.Path != "/gateway/v1/models" || r.Body != nil {
				t.Fatal("invalid catalog request")
			}
			io.WriteString(w, `{"data":[{"id":"writer_1.0"},{"id":"review-2"},{"id":"bad/path"},{"id":"fixture-account-key"}]}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" || r.Header.Get("Content-Type") != "application/json" || sends >= len(answers) {
			t.Fatal("unexpected run")
		}
		raw, err := io.ReadAll(r.Body)
		var req struct {
			Model, Instructions, Input string
			Output                     int      `json:"max_output_tokens"`
			Temperature                *float64 `json:"temperature"`
			TopP                       *float64 `json:"top_p"`
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err != nil || dec.Decode(&req) != nil || !json.Valid([]byte(req.Input)) || req.Output != 700 ||
			strings.Contains(string(raw), fixtureKey) || strings.Contains(string(raw), "private-env") ||
			strings.Contains(req.Instructions, "request-text") || !strings.Contains(req.Input, "request-text") {
			t.Fatal("invalid SDK request or credential boundary")
		}
		if sends < 3 {
			prefix := []string{planningPrompt, codingPrompt, reviewPrompt}[sends]
			if !strings.HasPrefix(req.Instructions, prefix) || !strings.Contains(req.Instructions, "operator-only") || req.Temperature == nil || *req.Temperature != 0 || req.TopP != nil {
				t.Fatal("role settings lost")
			}
		} else if strings.Contains(req.Instructions, "operator-only") || req.TopP == nil || *req.TopP != 0.5 || req.Temperature != nil {
			t.Fatal("unexpected goal settings")
		}
		if req.Model != []string{"writer_1.0", "writer_1.0", "review-2", "writer_1.0"}[sends] {
			t.Fatal("wrong alias")
		}
		io.WriteString(w, sdkTestCompletion(answers[sends]))
		sends++
	})
	ctx := t.Context()
	catalog, err := c.InspectCatalog(ctx)
	if err != nil || !catalog.Supported || !catalog.Limited || !slices.Equal(catalog.IDs, []string{"review-2", "writer_1.0"}) || sends != 0 {
		t.Fatal(catalog, err)
	}
	zero, half := 0.0, .5
	c.Options = Profile{Prompt: "operator-only", Temperature: &zero, MaxTokens: 700}
	task := Task{Title: "request-text", Files: map[string]string{"a.go": "x", ".env": "private-env"}}
	want := Usage{Input: 20, Output: 8, CacheRead: 4, CacheWrite: 3}
	plan, err := c.Plan(ctx, task)
	if err != nil || plan.Advice != "change x" || plan.Usage != want {
		t.Fatal(plan, err)
	}
	patch, err := c.Propose(ctx, task)
	if err != nil || patch.Changes["a.go"] != "y" || patch.Usage != want {
		t.Fatal(patch, err)
	}
	review, err := c.Review(ctx, task, patch)
	if err != nil || review.Approved || review.Feedback != "add a test" || review.Usage != want {
		t.Fatal(review, err)
	}
	c.Options.Temperature, c.Options.TopP = nil, &half
	draft, err := c.Decompose(ctx, GoalBrief{Title: "request-text", Description: "add tests"})
	if err != nil || len(draft.Steps) != 2 || draft.Usage != want || sends != 4 {
		t.Fatal(draft, err, sends)
	}
}

func TestAgentSDKValidation(t *testing.T) {
	high, x := 1.01, 1.0
	for _, profile := range []Profile{{Model: "bad/path"}, {Model: ".bad"}, {Model: "-a"}, {Model: "中文"}, {Model: strings.Repeat("a", 65)}, {TokenField: "max_tokens"}, {Reasoning: "low"}, {ResponseFormat: "json_object"}, {Temperature: &high}, {Temperature: &x, TopP: &x}} {
		if profile.ValidateFor(ProtocolAgentSDK) == nil {
			t.Fatal("accepted invalid profile", profile)
		}
	}
	if err := (Profile{Model: "0" + strings.Repeat("-", 63), ResponseFormat: "text", Temperature: &x}).ValidateFor(ProtocolAgentSDK); err != nil {
		t.Fatal(err)
	}
	c := sdkTestClient(func(http.ResponseWriter, *http.Request) { t.Fatal("invalid SDK request sent") })
	for _, key := range []string{"", " ", "part one", "x\ny"} {
		c.APIKey = key
		if _, err := c.Catalog(t.Context()); err == nil {
			t.Fatal("anonymous catalog")
		}
		if _, err := c.Plan(t.Context(), Task{Title: "test", Files: map[string]string{"a.go": "x"}}); err == nil {
			t.Fatal("anonymous generation")
		}
	}
	c.APIKey = fixtureKey
	c.BaseURL = "http://remote.invalid/v1"
	if _, err := c.Catalog(t.Context()); err == nil {
		t.Fatal("plaintext remote accepted")
	}
}

func TestAgentSDKBoundAlias(t *testing.T) {
	name := strings.Repeat("a", 64)
	suffix := "@" + strings.Repeat("0a", 32)
	id := name + suffix
	if !BoundSDKAlias(id) || (Profile{Model: id}).ValidateFor(ProtocolAgentSDK) != nil {
		t.Fatal("full length binding rejected")
	}
	for _, bad := range []string{name + "0" + suffix, name + "@", id + "0", id[:len(id)-1], name + strings.ToUpper(suffix), id + suffix, "_writer" + suffix, id + "\n"} {
		if BoundSDKAlias(bad) || (Profile{Model: bad}).ValidateFor(ProtocolAgentSDK) == nil {
			t.Fatal("accepted malformed binding", bad)
		}
	}
	c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Body != nil {
			t.Fatal("generation on catalog read")
		}
		fmt.Fprintf(w, `{"data":[{"id":%q},{"id":%q},{"id":"writer@invalid"}]}`, id, name)
	})
	got, err := c.InspectCatalog(t.Context())
	if err != nil || !got.Supported || !got.Limited || !slices.Equal(got.IDs, []string{name, id}) {
		t.Fatal(got, err)
	}
}

func TestAgentSDKBindingOutcome(t *testing.T) {
	const rejected = `{"status":"rejected"}`
	for _, tc := range []struct {
		name string
		code int
		raw  string
		kind string
	}{
		{"legacy", 400, rejected, "stale"},
		{"changed", 412, rejected, "stale"},
		{"extra", 412, `{"status":"rejected","hint":"private-value"}`, "unknown"},
		{"duplicate", 412, `{"status":"accepted","status":"rejected"}`, "unknown"},
		{"charged", 412, `{"status":"failed","usage":{"input_tokens":10,"output_tokens":0}}`, "charged"},
		{"unknown", 412, `{"status":"unknown"}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound := "reader@" + strings.Repeat("f", 64)
			sent := 0
			c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
				sent++
				var job struct{ Model string }
				if json.NewDecoder(r.Body).Decode(&job) != nil || job.Model != bound {
					t.Fatal("lost binding")
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.raw)
			})
			c.ReviewModel = bound
			c.Options = Profile{RateLimitRetries: 2}
			c.KeyPool, _ = NewKeyPool(fixtureKey, []string{"second-fixture-key"})
			p := Proposal{Changes: map[string]string{"a.go": "y"}}
			got, err := c.Review(t.Context(), Task{Title: "test", Files: map[string]string{"a.go": "x"}}, p)
			if err == nil || sent != 1 || got.Approved || errors.Is(err, ErrSDKBindingMismatch) != (tc.kind == "stale") ||
				UncertainResult(err) != (tc.kind == "unknown") || IsTransient(err) || IsAuthError(err) ||
				errors.Is(err, ErrSDKRunFailed) != (tc.kind == "charged") || strings.Contains(err.Error(), "private-value") {
				t.Fatal(err, got, sent)
			}
			if tc.kind == "charged" && got.Usage.Input != 10 || tc.kind == "stale" && got.Usage != (Usage{}) {
				t.Fatal("incorrect usage", got)
			}
		})
	}
}

func TestAgentSDKRunOutcomes(t *testing.T) {
	good := sdkTestCompletion(`{"advice":"ok"}`)
	failed := `{"status":"failed","usage":{"input_tokens":15,"output_tokens":0}}`
	for _, tc := range []struct {
		name      string
		code      int
		raw, kind string
	}{
		{"auth", 401, `{"status":"rejected"}`, "auth"},
		{"rate", 429, `{"status":"rejected"}`, "transient"},
		{"overload", 503, `{"status":"rejected"}`, "transient"},
		{"bad-request", 400, `{"status":"rejected"}`, "reject"},
		{"failed", 200, failed, "failed"}, {"http-failed", 502, failed, "failed"},
		{"queued", 202, `{"status":"queued","id":"private-reply"}`, "unknown"},
		{"unknown", 502, `{"status":"unknown"}`, "unknown"}, {"empty", 503, "", "unknown"},
		{"ambiguous-auth", 401, `{"status":"rejected","usage":null}`, "unknown"},
		{"ambiguous-rate", 429, `{"status":"rejected","usage":{"input_tokens":0,"output_tokens":0}}`, "unknown"},
		{"extra-rejection", 503, `{"status":"rejected","message":"private-reply"}`, "unknown"},
		{"duplicate", 503, `{"status":"running","status":"rejected"}`, "unknown"},
		{"error-success", 500, good, "unknown"}, {"async", 200, `{"status":"running"}`, "unknown"},
		{"extra", 200, strings.Replace(good, `"output":`, `"tool_calls":[],"output":`, 1), "unknown"},
		{"tools", 200, sdkTestCompletion(`{"advice":"ok","tool_calls":[]}`), "unknown"},
		{"extra-answer", 200, sdkTestCompletion(`{"advice":"ok"}{}`), "unknown"},
		{"credential", 200, sdkTestCompletion(`{"advice":"fixture-account-key"}`), "unknown"},
		{"wrong-case", 200, strings.Replace(good, "status", "Status", 1), "unknown"},
		{"null-output", 200, strings.Replace(failed, `"usage"`, `"output":null,"usage"`, 1), "unknown"},
		{"missing-usage", 200, `{"status":"completed","output":"{}"}`, "unknown"},
		{"missing-input", 200, strings.Replace(good, `"input_tokens":20,`, "", 1), "unknown"},
		{"negative", 200, strings.Replace(good, `"output_tokens":8`, `"output_tokens":-1`, 1), "unknown"},
		{"fractional", 200, strings.Replace(good, `"input_tokens":20`, `"input_tokens":1.5`, 1), "unknown"},
		{"cache", 200, strings.Replace(good, `"cache_read_tokens":4`, `"cache_read_tokens":18`, 1), "unknown"},
		{"zero-output", 200, strings.Replace(good, `"output_tokens":8`, `"output_tokens":0`, 1), "unknown"},
		{"duplicate-count", 200, strings.Replace(good, `"input_tokens":20`, `"input_tokens":20,"input_tokens":1`, 1), "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
				sends++
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.raw)
			})
			c.Options = Profile{RateLimitRetries: 2, Timeout: 1}
			plan, err := c.Plan(t.Context(), Task{Title: "test", Files: map[string]string{"a.go": "x"}})
			if err == nil || sends != 1 || plan.Advice != "" || UncertainResult(err) != (tc.kind == "unknown") || IsTransient(err) != (tc.kind == "transient") ||
				errors.Is(err, ErrSDKUnavailable) != (tc.kind == "transient") ||
				errors.Is(err, ErrSDKRejected) != (tc.kind == "auth" || tc.kind == "reject") ||
				IsAuthError(err) != (tc.kind == "auth") || errors.Is(err, ErrSDKRunFailed) != (tc.kind == "failed") || strings.Contains(err.Error(), "private-reply") || strings.Contains(err.Error(), fixtureKey) {
				t.Fatal(sends, plan, err)
			}
			if tc.kind == "failed" && plan.Usage != (Usage{Input: 15}) {
				t.Fatal("charged failure lost counters", plan.Usage)
			}
			if tc.name == "duplicate-count" && (!plan.Usage.Estimated || plan.Usage.Input < 48*1024+2656 || plan.Usage.CacheRead != 0) {
				t.Fatal("ambiguous token estimate", plan.Usage)
			}
		})
	}
}

func TestAgentSDKMeteredUnknown(t *testing.T) {
	const zero = `{"status":"unknown","usage":{"input_tokens":27,"output_tokens":0}}`
	for _, tc := range []struct {
		name    string
		code    int
		body    string
		metered bool
	}{
		{"gateway", 502, zero, true},
		{"rate", 429, zero, true},
		{"sync", 200, zero, true},
		{"async", 202, zero, false},
		{"redirect", 307, zero, false},
		{"missing", 502, strings.Replace(zero, `,"output_tokens":0`, "", 1), false},
		{"null", 502, strings.Replace(zero, `"output_tokens":0`, `"output_tokens":null`, 1), false},
		{"duplicate", 502, strings.Replace(zero, `"output_tokens":0`, `"output_tokens":0,"output_tokens":0`, 1), false},
		{"mixed", 502, strings.Replace(zero, `"usage"`, `"output":"{}","usage"`, 1), false},
		{"unknown-key", 502, strings.Replace(zero, `"usage"`, `"extra":true,"usage"`, 1), false},
		{"rejected", 502, strings.Replace(zero, "unknown", "rejected", 1), false},
		{"overflow", 502, strings.Replace(zero, `"output_tokens":0`, `"output_tokens":0,"cache_read_tokens":28`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
				sends++
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			})
			c.Options = Profile{RateLimitRetries: 2}
			out, err := c.Plan(t.Context(), Task{Title: "test", Files: map[string]string{"a.go": "x"}})
			if sends != 1 || out.Advice != "" || !UncertainResult(err) || IsTransient(err) || IsAuthError(err) ||
				SDKMeteredUnknown(err) != tc.metered || SDKRejection(err) != nil || SDKMeteredUnknown(errors.Join(err, errIncomplete)) {
				t.Fatal(sends, out, err)
			}
			if tc.metered && (out.Usage != (Usage{Input: 27}) || !SDKMeteredUnknown(fmt.Errorf("role: %w", err))) {
				t.Fatal("lost confirmed zero", out, err)
			}
		})
	}
}

func TestAgentSDKInvalidRoleContent(t *testing.T) {
	task := Task{Title: "test", Files: map[string]string{"a.go": "old"}}
	edit := `{"path":"a.go","before":"old","after":"new"}`
	for _, tc := range []struct {
		name, result string
		plan         bool
	}{
		{"empty-advice", `{"advice":"  "}`, true},
		{"long-advice", fmt.Sprintf(`{"advice":%q}`, strings.Repeat("a", 4097)), true},
		{"empty-summary", `{"summary":"  ","edits":[` + edit + `]}`, false},
		{"long-summary", fmt.Sprintf(`{"summary":%q,"edits":[%s]}`, strings.Repeat("b", 2049), edit), false},
		{"empty-edits", `{"summary":"private","edits":[]}`, false},
		{"too-many-edits", `{"summary":"private","edits":[` + strings.Repeat(edit+",", 64) + edit + `]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
				count++
				io.WriteString(w, sdkTestCompletion(tc.result))
			})
			var u Usage
			var err error
			if tc.plan {
				var plan Plan
				plan, err = c.Plan(t.Context(), task)
				u = plan.Usage
				if plan.Advice != "" {
					t.Fatal("invalid advice retained")
				}
			} else {
				var proposal Proposal
				proposal, err = c.Propose(t.Context(), task)
				u = proposal.Usage
				if proposal.Summary != "" || len(proposal.Changes) > 0 {
					t.Fatal("invalid proposal retained")
				}
			}
			if count != 1 || !errors.Is(err, ErrSDKRunFailed) || IsTransient(err) || UncertainResult(err) ||
				strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), ErrSDKRunFailed.Error()) ||
				u != (Usage{Input: 20, Output: 8, CacheRead: 4, CacheWrite: 3}) {
				t.Fatal(count, u, err)
			}
		})
	}
}

func TestAgentSDKCredentialRotation(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		var keys []string
		c := sdkTestClient(func(w http.ResponseWriter, r *http.Request) {
			keys = append(keys, r.Header.Get("Authorization"))
			if len(keys) == 1 {
				w.WriteHeader(429)
				if explicit {
					io.WriteString(w, `{"status":"rejected"}`)
				}
				return
			}
			io.WriteString(w, sdkTestCompletion(`{"advice":"ok"}`))
		})
		var err error
		c.KeyPool, err = NewKeyPool(fixtureKey, []string{"alternate-key"})
		if err != nil {
			t.Fatal(err)
		}
		checks := 0
		c.BeforeRetry = func(context.Context) error { checks++; return nil }
		plan, err := c.Plan(t.Context(), Task{Title: "test", Files: map[string]string{"a.go": "x"}})
		if explicit {
			if err != nil || plan.Advice != "ok" || checks != 1 || !slices.Equal(keys, []string{"Bearer " + fixtureKey, "Bearer alternate-key"}) {
				t.Fatal("rotation failed", err)
			}
		} else if !UncertainResult(err) || checks != 0 || len(keys) != 1 {
			t.Fatal("rotated despite missing rejection", err)
		}
	}
}
