package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestInspectCatalogSDKLimits(t *testing.T) {
	for _, rows := range []string{
		`{"id":"a","max_output_tokens":null}`,
		`{"id":"a","max_output_tokens":false}`,
		`{"id":"a","max_output_tokens":"32"}`,
		`{"id":"a","max_output_tokens":0}`,
		`{"id":"a","max_output_tokens":65537}`,
		`{"id":"a","max_output_tokens":12.5}`,
		`{"id":"a","Max_Output_Tokens":20}`,
		`{"id":"a","max_output_tokens":12,"max_output_tokens":11}`,
		`{"id":"a","max_output_tokens":12},{"id":"a","max_output_tokens":11}`,
		`{"id":"a"},{"id":"a","max_output_tokens":11}`,
	} {
		c := pooledClient(t, func(*http.Request) (*http.Response, error) {
			return poolReply(200, `{"data":[{"id":"first","max_output_tokens":5},`+rows+`]}`)
		})
		c.Protocol = ProtocolAgentSDK
		got, err := c.InspectCatalog(t.Context())
		if err != nil || got.Supported || got.IDs != nil || got.OutputLimits != nil {
			t.Errorf("invalid SDK limits accepted: %s, %+v, %v", rows, got, err)
		}
	}
	c := pooledClient(t, func(*http.Request) (*http.Response, error) {
		return poolReply(200, `{"data":[{"id":"a","max_output_tokens":1},{"id":"a","max_output_tokens":1},{"id":"b","max_output_tokens":65536},{"id":"c"}]}`)
	})
	c.Protocol = ProtocolAgentSDK
	got, err := c.CatalogDetails(t.Context())
	if err != nil || !got.Supported || !slices.Equal(got.IDs, []string{"a", "b", "c"}) ||
		len(got.OutputLimits) != 2 || got.OutputLimits["a"] != 1 || got.OutputLimits["b"] != 65536 {
		t.Fatal(got, err)
	}
}

func TestInspectCatalogUnavailableNeverPromotes(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		code           int
		body           string
	}{
		{"missing", "", 404, `{"data":[{"id":"not-real"}]}`},
		{"method", "", 405, ""},
		{"oversized", "", 200, `{"data":[]}` + strings.Repeat(" ", 2<<20)},
		{"bad utf8", "", 200, "{\"data\":[{\"id\":\"\xff\"}]}"},
		{"broken escape", "", 200, `{"data":[{"id":"\ud800"}]}`},
		{"null", "", 200, `{"data":null}`},
		{"missing array", "", 200, `{"object":"list"}`},
		{"error plus data", "", 200, `{"data":[{"id":"not-real"}],"error":{"code":401}}`},
		{"errors plus data", "", 200, `{"errors":[],"data":[{"id":"not-real"}]}`},
		{"model error", "", 200, `{"data":[{"id":"not-real","error":{"code":429}}]}`},
		{"error envelope", "anthropic", 200, `{"type":"error","data":[{"id":"not-real"}]}`},
		{"error model", "", 200, `{"data":[{"object":"error","id":"not-real"}]}`},
		{"success false", "", 200, `{"success":false,"data":[{"id":"not-real"}]}`},
		{"late model error", "", 200, `{"data":[` + strings.Repeat(`{"id":"a"},`, 4096) + `{"id":"bad","error":{}}]}`},
		{"ambiguous error", "", 200, `{"Error":{},"data":[{"id":"not-real"}]}`},
		{"duplicate array", "", 200, `{"data":[],"data":[{"id":"not-real"}]}`},
		{"duplicate escaped key", "", 200, `{"data":[{"id":"a","i\u0064":"b"}]}`},
		{"duplicate metadata", "", 200, `{"data":[{"id":"a"}],"info":{"x":1,"x":2}}`},
		{"wrong case", "", 200, `{"DATA":[{"id":"not-real"}]}`},
		{"model alias", "", 200, `{"data":[{"ID":"not-real"}]}`},
		{"model alias second", "", 200, `{"data":[{"id":"a","Id":"not-real"}]}`},
		{"trailing json", "", 200, `{"data":[{"id":"a"}]}{}`},
		{"mixed protocols", "", 200, `{"data":[{"id":"a"}],"models":[{"name":"a"}]}`},
		{"null model", "", 200, `{"data":[null]}`},
		{"nonstring id", "", 200, `{"data":[{"id":2}]}`},
		{"missing cursor", "anthropic", 200, `{"data":[{"id":"a"}],"has_more":true}`},
		{"null has_more", "anthropic", 200, `{"data":[{"id":"a"}],"has_more":null}`},
		{"duplicate cursor", "anthropic", 200, `{"data":[{"id":"a"}],"has_more":true,"last_id":"one","last_id":"two"}`},
		{"invalid cursor", "anthropic", 200, `{"data":[],"has_more":true,"last_id":42}`},
		{"models and error", "gemini", 200, `{"models":[{"name":"models/a"}],"error":{}}`},
		{"token alias", "gemini", 200, `{"models":[{"name":"a"}],"nextpagetoken":"oops"}`},
		{"null token", "gemini", 200, `{"models":[{"name":"a"}],"nextPageToken":null}`},
		{"methods alias", "gemini", 200, `{"models":[{"name":"a","SupportedGenerationMethods":[]}]}`},
		{"methods null element", "gemini", 200, `{"models":[{"name":"a","supportedGenerationMethods":["generateContent",null]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
				n++
				if r.Method != "GET" || r.Body != nil || n > 4 {
					t.Fatal("unexpected catalog request")
				}
				if n%2 == 1 {
					return poolReply(401, "")
				}
				return poolReply(tc.code, tc.body)
			})
			c.Protocol = tc.protocol
			got, err := c.InspectCatalog(t.Context())
			if err != nil || got.IDs != nil || got.Supported || got.Limited || got.KeyNumber != 2 || n != 2 {
				t.Fatalf("invalid page supported=%v limited=%v ordinal=%d ids=%d requests=%d err=%v", got.Supported, got.Limited, got.KeyNumber, len(got.IDs), n, err)
			}
			ids, err := c.Catalog(t.Context())
			if ids != nil || err != nil || n != 4 {
				t.Fatal("legacy contract changed")
			}
			want := KeyHealth{Total: 2, Preferred: 1, Rejected: 2, LastRejected: 1, Switches: 2}
			if c.KeyPool.Health() != want {
				t.Fatal("invalid response changed preferred key or rejection counters")
			}
		})
	}
}

func TestInspectCatalogCompleteness(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, body string
		limited              bool
		want                 []string
	}{
		{"empty", "", `{"data":[]}`, false, []string{}},
		{"sorted unique", "openai", `{"object":"list","data":[{"id":"b"},{"id":"a"},{"id":"a"}]}`, false, []string{"a", "b"}},
		{"filtered", "", `{"data":[{"id":"ok"},{"id":"agent-private-first"},{"id":"x-agent-private-second"},{"id":"sk-1234567890123456"},{"id":" bad"},{"id":"a\nb"},{"id":""}]}`, true, []string{"ok"}},
		{"all filtered", "", `{"data":[{"id":"agent-private-first"}]}`, true, []string{}},
		{"unsupported paging", "", `{"data":[{"id":"a"}],"has_more":true,"last_id":"a"}`, true, []string{"a"}},
		{"foreign link", "", `{"data":[{"id":"a"}],"links":{"next":"https://other.invalid"}}`, true, []string{"a"}},
		{"second page implied", "", `{"data":[{"id":"a"}],"total":23}`, true, []string{"a"}},
		{"pagination object", "", `{"data":[{"id":"a"}],"pagination":{"next":"next"}}`, true, []string{"a"}},
		{"alternate indicator", "", `{"data":[{"id":"a"}],"hasNextPage":true}`, true, []string{"a"}},
		{"known complete", "", `{"data":[{"id":"a"}],"total_count":1,"hasNextPage":false}`, false, []string{"a"}},
		{"alternate token", "", `{"data":[{"id":"a"}],"next_cursor":"opaque"}`, true, []string{"a"}},
		{"anthropic done", "anthropic", `{"data":[{"id":"a"}],"has_more":false,"last_id":"a"}`, false, []string{"a"}},
		{"gemini only generative", "gemini", `{"models":[{"name":"models/emb","supportedGenerationMethods":["embedContent"]},{"name":"models/a","supportedGenerationMethods":["generateContent"]}]}`, false, []string{"a"}},
		{"gemini invalid paths", "gemini", `{"models":[{"name":"models/../a"},{"name":"models/b"},{"name":"models/"}]}`, true, []string{"b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
				if n != 0 || r.URL.Host != "pool.invalid" || r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Body != nil {
					t.Fatal("unexpected request")
				}
				n++
				return poolReply(200, tc.body)
			})
			c.Protocol = tc.protocol
			got, err := c.InspectCatalog(t.Context())
			if err != nil || !got.Supported || got.Limited != tc.limited || got.KeyNumber != 1 || got.IDs == nil || !slices.Equal(got.IDs, tc.want) || n != 1 {
				t.Fatalf("wrong catalog classification: supported=%v limited=%v ids=%d err=%v", got.Supported, got.Limited, len(got.IDs), err)
			}
		})
	}
}

func TestInspectCatalogOrdinalsAndErrors(t *testing.T) {
	for _, key := range []string{"", testPrimary} {
		calls := 0
		c := &Client{BaseURL: "https://catalog.invalid/v1", APIKey: key, HTTPClient: &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if (r.Header.Get("Authorization") == "") != (key == "") {
				t.Fatal("unexpected authorization")
			}
			return poolReply(200, `{"data":[{"id":"ok"}]}`)
		})}}
		got, err := c.InspectCatalog(t.Context())
		if err != nil || !got.Supported || (got.KeyNumber == 0) != (key == "") || got.KeyNumber > 1 || calls != 1 {
			t.Fatal("unexpected key ordinal")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		got, err = c.InspectCatalog(ctx)
		if !errors.Is(err, context.Canceled) || got.KeyNumber != 0 || calls != 1 {
			t.Fatal("reported unsent request")
		}
	}
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) { return poolReply(403, testPrimary) })
	got, err := c.InspectCatalog(t.Context())
	if err == nil || !IsAuthError(err) || strings.Contains(err.Error(), testPrimary) || got.KeyNumber != 2 || got.Supported || got.IDs != nil {
		t.Fatal("failed request not attributed correctly")
	}
}

func TestInspectCatalogNoUsableModelNeverPromotes(t *testing.T) {
	for _, body := range []string{`{"data":[]}`, `{"data":[{"id":"agent-private-second"}]}`} {
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") == "Bearer "+testPrimary {
				return poolReply(403, "")
			}
			return poolReply(200, body)
		})
		got, err := c.InspectCatalog(t.Context())
		if err != nil || !got.Supported || len(got.IDs) != 0 || got.KeyNumber != 2 || c.KeyPool.Health().Preferred != 1 {
			t.Fatal("empty catalog promoted another key")
		}
	}
}

func TestInspectCatalogPaginationIsolation(t *testing.T) {
	n := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		n++
		after, key := r.URL.Query().Get("after_id"), r.Header.Get("x-api-key")
		switch {
		case n == 1 && after == "" && key == testPrimary:
			return poolReply(200, `{"data":[{"id":"first"},{"id":" bad"}],"has_more":true,"last_id":"opaque"}`)
		case n == 2 && after == "opaque" && key == testPrimary:
			return poolReply(429, testPrimary)
		case n == 3 && after == "" && key == testSecondary:
			return poolReply(200, `{"data":[{"id":"second"}],"has_more":false}`)
		default:
			t.Fatal("key-scoped cursor reused")
			return nil, nil
		}
	})
	c.Protocol = "anthropic"
	got, err := c.InspectCatalog(t.Context())
	if err != nil || n != 3 || got.KeyNumber != 2 || got.Limited || !got.Supported || !slices.Equal(got.IDs, []string{"second"}) || c.KeyPool.Health().Preferred != 2 {
		t.Fatal("incomplete restart after key switch")
	}
}

func TestInspectCatalogInvalidContinuationClearsPrefix(t *testing.T) {
	for _, token := range []string{" ", "opaque space", "a\nb", "a\u202eb", "https://other.invalid", testSecondary, "x-" + testPrimary, "sk-1234567890123456", strings.Repeat("x", 4097), "repeat", "bad-page"} {
		calls := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 2 && token == "bad-page" {
				return poolReply(200, `{"models":[],"error":{"code":401}}`)
			}
			if calls > 1 && (token != "repeat" || calls != 2) {
				t.Fatal("unsafe cursor replay")
			}
			return poolReply(200, fmt.Sprintf(`{"models":[{"name":"first"}],"nextPageToken":%q}`, token))
		})
		c.Protocol = "gemini"
		got, err := c.InspectCatalog(t.Context())
		if (err == nil) != (token == "bad-page") || got.Supported || got.IDs != nil || got.KeyNumber != 1 || c.KeyPool.Health().Switches != 0 || err != nil && err.Error() != "invalid model catalog cursor" {
			t.Fatal("invalid continuation yielded a result or leaked diagnostics")
		}
	}
}

func TestInspectCatalogBounds(t *testing.T) {
	t.Run("pages", func(t *testing.T) {
		n := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			n++
			return poolReply(200, fmt.Sprintf(`{"models":[{"name":"a%d"}],"nextPageToken":"page%d"}`, n, n))
		})
		c.Protocol = "gemini"
		got, err := c.InspectCatalog(t.Context())
		if err != nil || !got.Supported || !got.Limited || n != 8 || len(got.IDs) != 8 {
			t.Fatal("expected useful bounded prefix")
		}
		if ids, err := c.Catalog(t.Context()); err != errCatalogPageLimit || ids != nil || n != 16 {
			t.Fatal("changed legacy page limit")
		}
	})
	t.Run("entries", func(t *testing.T) {
		raw := `{"data":[` + strings.Repeat(`{"id":"a"},`, 4096) + `{"id":"ignored"}]}`
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) { return poolReply(200, raw) })
		got, err := c.InspectCatalog(t.Context())
		if err != nil || !got.Supported || !got.Limited || !slices.Equal(got.IDs, []string{"a"}) {
			t.Fatal("expected bounded compact prefix")
		}
		if ids, err := c.Catalog(t.Context()); err != errCatalogIDLimit || ids != nil {
			t.Fatal("changed legacy ID limit")
		}
	})
}

// A blocked request can finish after another caller rotates the shared pool.
// Each result must describe its own credential, even if preferences change.
func TestInspectCatalogConcurrentKeyAttribution(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + testPrimary:
			if first.CompareAndSwap(false, true) {
				close(started)
				select {
				case <-release:
					return poolReply(200, `{"data":[{"id":"original"}]}`)
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return poolReply(401, "")
		case "Bearer " + testSecondary:
			return poolReply(200, `{"data":[{"id":"rotated"}]}`)
		}
		return nil, errors.New("unexpected credential")
	})
	var wg sync.WaitGroup
	run := func(key int, id string) {
		defer wg.Done()
		result, err := c.InspectCatalog(t.Context())
		if err != nil || result.KeyNumber != key || !result.Supported || result.Limited || !slices.Equal(result.IDs, []string{id}) {
			t.Error("request and credential attribution differ")
		}
	}
	wg.Add(1)
	go run(1, "original")
	<-started
	var rotated sync.WaitGroup
	for range 24 {
		wg.Add(1)
		rotated.Add(1)
		go func() { defer rotated.Done(); run(2, "rotated") }()
	}
	rotated.Wait()
	h := c.KeyPool.Health()
	close(release)
	wg.Wait()
	if h.Preferred != 2 || h.Switches == 0 || h.Switches != h.Rejected || h.LastRejected != 1 {
		t.Fatal("inconsistent health while lookups overlapped")
	}
}
