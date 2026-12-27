package agent

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProbeModels(t *testing.T) {
	const writer = `{"data":[{"id":"writer"}]}`
	for _, tc := range []struct {
		name, review, body string
		status             int
		listed, failed     bool
	}{
		{"both models", "review", `{"data":[{"id":"review"},{"id":"writer"}]}`, 200, true, false},
		{"implicit reviewer", "", writer, 200, true, false},
		{"missing reviewer", "review", writer, 200, false, false},
		{"missing writer", "review", `{"data":[{"id":"review"}]}`, 200, false, false},
		{"no catalog", "", "", 404, false, false},
		{"unsupported method", "", "", 405, false, false},
		{"malformed", "", "{", 200, false, false},
		{"oversize", "", strings.Repeat(" ", (2<<20)+1) + writer, 200, false, false},
		{"auth failure", "", "private provider diagnostic", 401, false, true},
		{"redirect", "", writer, 307, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			tr := catalogTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet || r.URL.String() != "https://provider.invalid/v1/models" || r.Body != nil || r.Header.Get("Authorization") != "Bearer test-secret" {
					t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL.Path)
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			c := Client{BaseURL: "https://provider.invalid/v1/", APIKey: "test-secret", Model: "writer", ReviewModel: tc.review, HTTPClient: &http.Client{Transport: tr}}
			listed, err := c.ProbeModels(t.Context())
			if listed != tc.listed || (err != nil) != tc.failed || calls != 1 {
				t.Fatalf("listed=%v err=%v calls=%d", listed, err, calls)
			}
			if err != nil && (strings.Contains(err.Error(), "private provider") || strings.Contains(err.Error(), "test-secret")) {
				t.Fatal("catalog error leaked server response or key")
			}
		})
	}
}

func TestProbeRefusesUnsafeEndpoints(t *testing.T) {
	tr := catalogTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unsafe request sent"); return nil, nil })
	for _, base := range []string{"http://provider.invalid/v1", "https://key@example.invalid", "https://example.invalid?token=x"} {
		c := Client{BaseURL: base, Model: "writer", HTTPClient: &http.Client{Transport: tr}}
		if ok, err := c.ProbeModels(t.Context()); ok || err == nil {
			t.Error("accepted invalid model endpoint")
		}
	}
}
