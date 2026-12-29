package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

const testPrimary = "agent-private-first"
const testSecondary = "agent-private-second"

func pooledClient(t *testing.T, tr catalogTransport, more ...string) *Client {
	t.Helper()
	p, err := NewKeyPool(testPrimary, append([]string{testSecondary}, more...))
	if err != nil {
		t.Fatal(err)
	}
	return &Client{BaseURL: "https://pool.invalid/v1", Model: "test", APIKey: testPrimary, KeyPool: p, HTTPClient: &http.Client{Transport: tr}}
}

func poolReply(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestModelPoolSwitchOncePerKeyAndPreferSuccess(t *testing.T) {
	const third = "agent-private-third"
	const last = "agent-private-last"
	expected := []string{testPrimary, testSecondary, third, last, last}
	n := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		if n >= len(expected) || r.Method != "POST" || r.URL.String() != "https://pool.invalid/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+expected[n] {
			t.Fatal("unexpected dispatch or wrong credential")
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "agent-private") {
			t.Fatal("key sent inside prompt")
		}
		n++
		if n <= 3 {
			return poolReply([]int{401, 403, 429}[n-1], testSecondary)
		}
		return poolReply(200, `{"usage":{"prompt_tokens":90,"completion_tokens":6},"choices":[{"message":{"content":"{\"advice\":\"ok\"}"}}]}`)
	}, third, last)
	for range 2 {
		got, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
		if err != nil || got.Advice != "ok" || got.Usage != (Usage{Input: 90, Output: 6}) {
			t.Fatalf("request not completed once: %v", err)
		}
	}
	want := KeyHealth{Total: 4, Preferred: 4, Rejected: 2, Limited: 1, Switches: 3, LastRejected: 2, LastLimited: 3}
	if n != len(expected) || c.KeyPool.Health() != want {
		t.Fatalf("calls=%d health=%+v", n, c.KeyPool.Health())
	}
	c.HTTPClient = nil
	b, err := json.Marshal([]any{c, c.KeyPool, c.KeyPool.Health()})
	if err != nil || strings.Contains(string(b), "agent-private") {
		t.Fatal("credentials serialized")
	}
}

func TestModelPoolNoUnsafeReplay(t *testing.T) {
	for _, tc := range []struct {
		code, calls     int
		transient, auth bool
	}{
		{400, 1, false, false}, {401, 2, false, true}, {403, 2, false, true}, {429, 2, true, false},
		{307, 1, false, false}, {408, 1, true, false}, {503, 1, true, false}, {0, 1, true, false}, {200, 1, false, false},
	} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			n := 0
			c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
				n++
				if tc.code == 0 {
					return nil, errors.New(testSecondary)
				}
				if tc.code == 200 {
					// The first key cannot reflect another key, even through an escaped JSON string.
					return poolReply(200, `{"usage":{"prompt_tokens":42,"completion_tokens":2},"choices":[{"message":{"content":"{\"advice\":\"abc\\u0061gent-private-second\"}"}}]}`)
				}
				return poolReply(tc.code, testPrimary)
			})
			result, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "x"}})
			if err == nil || strings.Contains(err.Error(), "agent-private") || result.Advice != "" || n != tc.calls || IsTransient(err) != tc.transient || IsAuthError(err) != tc.auth {
				t.Fatalf("bad classification or leakage: calls=%d", n)
			}
			if tc.code == 200 && result.Usage != (Usage{Input: 42, Output: 2}) {
				t.Fatal("discarded recorded use")
			}
		})
	}
}

func TestModelPoolCatalogRestartOnSwitch(t *testing.T) {
	n := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		n++
		token := r.URL.Query().Get("pageToken")
		key := r.Header.Get("x-goog-api-key")
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), "agent-private") {
			t.Fatal("unexpected credentials")
		}
		switch {
		case n == 1 && token == "" && key == testPrimary:
			return poolReply(200, `{"models":[{"name":"models/first-only"}],"nextPageToken":"opaque"}`)
		case n == 2 && token == "opaque" && key == testPrimary:
			return poolReply(429, testPrimary)
		case n == 3 && token == "" && key == testSecondary:
			return poolReply(200, `{"models":[{"name":"models/valid"},{"name":"models/agent-private-first"},{"name":"models/agent-private-second"}]}`)
		default:
			t.Fatal("cursor or key escaped lookup")
		}
		return nil, nil
	})
	c.Protocol = "gemini"
	ids, err := c.Catalog(t.Context())
	if err != nil || n != 3 || !slices.Equal(ids, []string{"valid"}) || c.KeyPool.Health().Preferred != 2 {
		t.Fatal("wrong catalog, incomplete redaction or incorrect key preference")
	}
}

func TestModelPoolCancellationAndMismatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return poolReply(429, "")
	})
	_, _ = c.Catalog(ctx)
	if calls != 1 || c.KeyPool.Health().Switches != 0 {
		t.Fatal("retried a cancelled catalog request")
	}
	if _, err := c.Catalog(ctx); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("dispatched after cancellation")
	}
	c.APIKey = "unrelated"
	if _, err := c.Catalog(t.Context()); err == nil || calls != 1 {
		t.Fatal("accepted a mismatched provider pool")
	}
}

func TestModelPoolConcurrentRefusals(t *testing.T) {
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) { return poolReply(403, testPrimary) })
	const count = 32
	var wg sync.WaitGroup
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Catalog(t.Context()); !IsAuthError(err) {
				t.Error("incorrect error class")
			}
		}()
	}
	wg.Wait()
	h := c.KeyPool.Health()
	if h.Switches != count || h.Rejected != count*2 || h.LastRejected != 2 {
		t.Fatalf("lost observations %+v", h)
	}
}
