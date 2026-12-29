package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtureKey = "fixture-account-key"

func checkHeaders(t *testing.T, r *http.Request, protocol string) {
	t.Helper()
	want := map[string]string{"openai": "Authorization", "anthropic": "X-Api-Key", "gemini": "X-Goog-Api-Key"}[protocol]
	for _, h := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"} {
		key := ""
		if h == want {
			key = fixtureKey
			if h == "Authorization" {
				key = "Bearer " + key
			}
		}
		if r.Header.Get(h) != key {
			t.Errorf("unexpected %s authentication", h)
		}
	}
	if protocol == "anthropic" && r.Header.Get("anthropic-version") != "2023-06-01" {
		t.Error("missing version")
	}
	if strings.Contains(r.URL.String(), fixtureKey) {
		t.Error("key in URL")
	}
}

// Run both sides of net/http over in-memory connections even on Go 1.24,
// where httptest.Server would require a loopback network exception.
type providerListener struct {
	pending chan net.Conn
	done    chan struct{}
	once    sync.Once
}

func (l *providerListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *providerListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *providerListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.pending:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func providerHTTP(t *testing.T, h http.HandlerFunc) *http.Client {
	t.Helper()
	l := &providerListener{pending: make(chan net.Conn), done: make(chan struct{})}
	s := &http.Server{Handler: h}
	stopped := make(chan error, 1)
	go func() { stopped <- s.Serve(l) }()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		left, right := net.Pipe()
		select {
		case l.pending <- left:
			return right, nil
		case <-ctx.Done():
		case <-l.done:
		}
		left.Close()
		right.Close()
		return nil, net.ErrClosed
	}}
	t.Cleanup(func() {
		tr.CloseIdleConnections()
		s.Close()
		if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

// Use real local HTTP and each provider's wire shape, with no external key,
// so changes to routing, headers, generation and result decoding all surface.
func TestNativePlanProposeAndReview(t *testing.T) {
	for _, protocol := range []string{"anthropic", "gemini"} {
		t.Run(protocol, func(t *testing.T) {
			responses := []string{
				`{"advice":"update x"}`,
				`{"summary":"fix","edits":[{"path":"a.go","before":"x","after":"y"}]}`,
				`{"approved":true,"feedback":"ok"}`,
			}
			i := 0
			client := providerHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				checkHeaders(t, r, protocol)
				if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || i >= len(responses) {
					t.Error("unexpected HTTP request")
					w.WriteHeader(400)
					return
				}
				b, err := io.ReadAll(r.Body)
				if err != nil || strings.Contains(string(b), fixtureKey) || strings.Contains(string(b), "private-env") || strings.Contains(string(b), "response_format") {
					t.Error("bad payload boundaries")
				}
				model := "writer-1.0"
				if i == 2 {
					model = "critic"
				}
				text := responses[i]
				systemPrompt := []string{planningPrompt, codingPrompt, reviewPrompt}[i]
				i++
				var sys, user string
				if protocol == "anthropic" {
					var in struct {
						Model, System string
						Messages      []struct{ Role, Content string }
						Max           int      `json:"max_tokens"`
						Temp          *float64 `json:"temperature"`
					}
					if r.URL.Path != "/gateway/v1/messages" || json.Unmarshal(b, &in) != nil || in.Model != model || in.Max != 700 || in.Temp == nil || *in.Temp != 0 || len(in.Messages) != 1 || in.Messages[0].Role != "user" {
						t.Error("invalid Messages request")
						return
					}
					sys, user = in.System, in.Messages[0].Content
					fmt.Fprintf(w, `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"ignored"},{"type":"text","text":%q}],"usage":{"input_tokens":10,"cache_creation_input_tokens":4,"cache_read_input_tokens":6,"output_tokens":9}}`, text)
				} else {
					var in struct {
						SystemInstruction struct{ Parts []struct{ Text string } }
						Contents          []struct {
							Role  string
							Parts []struct{ Text string }
						}
						GenerationConfig struct {
							MaxOutputTokens   int
							ResponseMimeType  string
							Temperature, TopP *float64
						}
					}
					if r.URL.Path != "/gateway/v1beta/models/"+model+":generateContent" || json.Unmarshal(b, &in) != nil || len(in.SystemInstruction.Parts) != 1 || len(in.Contents) != 1 || in.Contents[0].Role != "user" || len(in.Contents[0].Parts) != 1 {
						t.Error("invalid generateContent request")
						return
					}
					g := in.GenerationConfig
					if g.MaxOutputTokens != 700 || g.ResponseMimeType != "application/json" || g.Temperature == nil || *g.Temperature != 0 || g.TopP == nil || *g.TopP != 0.5 {
						t.Error("bad Gemini generation settings")
					}
					sys, user = in.SystemInstruction.Parts[0].Text, in.Contents[0].Parts[0].Text
					fmt.Fprintf(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"ignored"},{"text":%q},{"text":%q}]}}],"usageMetadata":{"promptTokenCount":20,"cachedContentTokenCount":5,"candidatesTokenCount":6,"thoughtsTokenCount":3}}`, text[:3], text[3:])
				}
				if !strings.HasPrefix(sys, systemPrompt) || !strings.Contains(sys, "operator") || strings.Contains(sys, "request-text") || !strings.Contains(user, "request-text") {
					t.Error("incorrect system and task boundary")
				}
			})
			temp, topP := 0.0, 0.5
			c := Client{BaseURL: "http://127.0.0.1/gateway/v1", HTTPClient: client, Model: "writer-1.0", ReviewModel: "critic", Protocol: protocol, APIKey: fixtureKey, Options: Profile{Temperature: &temp, MaxTokens: 700, Prompt: "operator"}}
			if protocol == "gemini" {
				c.BaseURL += "beta/"
				c.Model = "models/" + c.Model
				c.Options.TopP = &topP
			}
			task := Task{Title: "request-text", Files: map[string]string{"a.go": "x", ".env": "private-env"}}
			usage := Usage{Input: 20, Output: 9}
			if protocol == "anthropic" {
				usage.CacheRead, usage.CacheWrite = 6, 4
			} else {
				usage.CacheRead = 5
			}
			plan, err := c.Plan(t.Context(), task)
			if err != nil || plan.Advice != "update x" || plan.Usage != usage {
				t.Fatal("planner", plan, err)
			}
			task.Advice = plan.Advice
			p, err := c.Propose(t.Context(), task)
			if err != nil || p.Changes["a.go"] != "y" || p.Usage != usage {
				t.Fatal("proposal", p, err)
			}
			r, err := c.Review(t.Context(), task, p)
			if err != nil || !r.Approved || r.Feedback != "ok" || r.Usage != usage {
				t.Fatal("review", r, err)
			}
		})
	}
}

func TestNativeCatalogPagination(t *testing.T) {
	for _, protocol := range []string{"anthropic", "gemini"} {
		t.Run(protocol, func(t *testing.T) {
			const token = "opaque+/=ab&x=1"
			calls := 0
			tr := catalogTransport(func(r *http.Request) (*http.Response, error) {
				checkHeaders(t, r, protocol)
				if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Body != nil {
					t.Error("invalid catalog access")
				}
				page := calls % 2
				calls++
				field, size, want := "after_id", "limit", []string{
					`{"data":[{"id":"z"},{"id":"fixture-account-key-leak"}],"has_more":true,"last_id":"opaque+/=ab&x=1"}`,
					`{"data":[{"id":"z"},{"id":"b"}],"has_more":false,"last_id":"b"}`,
				}
				if protocol == "gemini" {
					field, size, want = "pageToken", "pageSize", []string{
						`{"models":[{"name":"models/no","supportedGenerationMethods":["embedContent"]},{"name":"models/z","supportedGenerationMethods":["generateContent"]},{"name":"models/fixture-account-key"}],"nextPageToken":"opaque+/=ab&x=1"}`,
						`{"models":[{"name":"models/z"},{"name":"models/../bad"},{"name":"models/b"}]}`,
					}
				}
				q := r.URL.Query()
				if q.Get(size) != "100" || len(q) != page+1 || q.Get(field) != []string{"", token}[page] {
					t.Fatal("cursor isolation", q)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(want[page]))}, nil
			})
			c := Client{Protocol: protocol, BaseURL: "https://private.invalid/v1/", APIKey: fixtureKey, Model: "b", ReviewModel: "z", HTTPClient: &http.Client{Transport: tr}}
			if protocol == "gemini" {
				c.Model = "models/b"
			}
			ids, err := c.Catalog(t.Context())
			if err != nil || !slices.Equal(ids, []string{"b", "z"}) || calls != 2 {
				t.Fatal("catalog", ids, err, calls)
			}
			ok, err := c.ProbeModels(t.Context())
			if err != nil || !ok || calls != 4 {
				t.Fatal("probe", err, calls)
			}
		})
	}
}

func TestCatalogCursorLoopBound(t *testing.T) {
	calls := 0
	tr := catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"models":[],"nextPageToken":"again"}`))}, nil
	})
	c := Client{Protocol: "gemini", BaseURL: "https://private.invalid/v1beta/", HTTPClient: &http.Client{Transport: tr}}
	if _, err := c.Catalog(t.Context()); err == nil || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestNativeRejectBeforeRequest(t *testing.T) {
	var high, mid = 1.2, 0.5
	for _, tc := range []struct {
		protocol string
		options  Profile
	}{
		{"unknown", Profile{}},
		{"anthropic", Profile{Temperature: &high}},
		{"anthropic", Profile{Temperature: &mid, TopP: &mid}},
		{"anthropic", Profile{Reasoning: "medium"}},
		{"anthropic", Profile{ResponseFormat: "json_object"}},
		{"gemini", Profile{TokenField: "max_tokens"}},
		{"gemini", Profile{Reasoning: "high"}},
	} {
		if err := tc.options.ValidateFor(tc.protocol); err == nil {
			t.Error("accepted invalid settings", tc)
		}
	}
	c := Client{BaseURL: "https://private.invalid/v1beta", Protocol: "gemini", HTTPClient: &http.Client{Transport: transport{func(w http.ResponseWriter, r *http.Request) { t.Fatal("sent invalid request") }}}}
	for _, id := range []string{"..", "a/b", "models/", "models/models/b", "../a", "a%2fb", "b?key=v", "a:countTokens", "x#fragment", "\\a", "💻"} {
		c.Model = id
		if _, err := c.Plan(t.Context(), Task{Files: map[string]string{"a.go": "x"}}); err == nil {
			t.Errorf("accepted model %q", id)
		}
	}
}

func TestNativeFailureAndUsage(t *testing.T) {
	for _, tc := range []struct{ protocol, wire string }{
		{"anthropic", `{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"approved\":true}"}],"usage":{"input_tokens":5,"output_tokens":4}}`},
		{"anthropic", `{"stop_reason":"end_turn","content":[{"type":"tool_use"},{"type":"text","text":"{\"approved\":true}"}],"usage":{"input_tokens":5,"output_tokens":4}}`},
		{"anthropic", `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"approved\":true,\"feedback\":\"fixture-account-key\"}"}],"usage":{"input_tokens":5,"output_tokens":4}}`},
		{"gemini", `{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"{\"approved\":true}"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4}}`},
		{"gemini", `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{}},{"text":"{\"approved\":true}"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4}}`},
		{"gemini", `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"{\"approved\":true}"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4}}`},
		{"gemini", `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4}}`},
		{"openai", `{"choices":[{"finish_reason":"stop","message":{"content":"{\"approved\":true}","refusal":"denied"}}],"usage":{"prompt_tokens":5,"completion_tokens":4}}`},
		{"openai", `{"choices":[{"finish_reason":"stop","message":{"content":"{\"approved\":true}","tool_calls":[{}]}}],"usage":{"prompt_tokens":5,"completion_tokens":4}}`},
	} {
		mock := transport{func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.wire) }}
		c := Client{Protocol: tc.protocol, BaseURL: "https://test.invalid", APIKey: fixtureKey, Model: "model", HTTPClient: &http.Client{Transport: mock}}
		review, err := c.Review(t.Context(), Task{}, Proposal{Changes: map[string]string{"a": "x"}})
		if err == nil || IsTransient(err) || review.Approved || review.Usage != (Usage{Input: 5, Output: 4}) || strings.Contains(err.Error(), fixtureKey) {
			t.Fatalf("%s unexpected result %+v %v", tc.protocol, review, err)
		}
	}
}

func TestModelErrorsAndRedaction(t *testing.T) {
	for _, status := range []int{0, 307, 400, 401, 403, 408, 429, 500, 529} {
		calls := 0
		tr := catalogTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New("network detail " + fixtureKey)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(fixtureKey)), Header: http.Header{"Location": {"https://other.invalid"}}}, nil
		})
		c := Client{Protocol: "anthropic", BaseURL: "https://test.invalid", APIKey: fixtureKey, Model: "m", HTTPClient: &http.Client{Transport: tr}}
		_, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
		if err == nil || strings.Contains(err.Error(), fixtureKey) || calls != 1 {
			t.Fatal(status, err, calls)
		}
		wrapped := fmt.Errorf("provider: %w", err)
		if IsTransient(wrapped) != slices.Contains([]int{0, 408, 429, 500, 529}, status) || IsAuthError(wrapped) != (status == 401 || status == 403) {
			t.Fatal(status, err)
		}
	}
	if IsTransient(context.Canceled) || !IsTransient(context.DeadlineExceeded) {
		t.Fatal("cancellation handling")
	}
}

func TestAmbiguousModelAnswersFailClosed(t *testing.T) {
	for _, answer := range []string{
		`{"approved":false,"approved":true}`,
		`{"approved":false,"Approved":true}`,
		`{"approved":false,"\u0061pproved":true}`,
		`{"approved":true,"feedback":"fixture-\u0061ccount-key"}`,
		`{"approved":true,"feedback":"\u0000"}`,
		`{"summary":"fix","edits":[{"path":"x","path":"y","before":"","after":"z"}]}`,
	} {
		mock := transport{func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, answer)
		}}
		c := Client{Model: "writer", BaseURL: "https://provider.invalid", APIKey: fixtureKey, HTTPClient: &http.Client{Transport: mock}}
		task := Task{Files: map[string]string{"a": "b"}}
		if strings.Contains(answer, "edits") {
			if p, err := c.Propose(t.Context(), task); err == nil || p.Changes != nil {
				t.Fatal("ambiguous edit accepted")
			}
			continue
		}
		if r, err := c.Review(t.Context(), task, Proposal{Changes: map[string]string{"a": "c"}}); err == nil || r.Approved || strings.Contains(err.Error(), fixtureKey) {
			t.Fatal("ambiguous verdict accepted")
		}
	}
}
