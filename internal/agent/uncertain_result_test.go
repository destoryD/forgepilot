package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/testhttp"
)

func uncertainClient(t *testing.T, serve http.HandlerFunc) *Client {
	t.Helper()
	s := testhttp.New(t, serve)
	return &Client{BaseURL: s.URL + "/private-path", Model: "test", APIKey: fixtureKey, HTTPClient: s.Client}
}

func unknownPost(t *testing.T, err, cause error) {
	t.Helper()
	for _, e := range []error{err, fmt.Errorf("role: %w", err), errors.Join(statusError(503), err)} {
		if !UncertainResult(e) || !errors.Is(e, cause) || IsTransient(e) || IsAuthError(e) {
			t.Fatalf("unexpected result classification %v", e)
		}
		for _, s := range []string{fixtureKey, "private-path", "private diagnostics", "127.0.0.1", "private-reply"} {
			if strings.Contains(e.Error(), s) {
				t.Fatal("error disclosed sensitive detail", s)
			}
		}
	}
}

func TestUncertainResultDroppedResponseAfterWrite(t *testing.T) {
	var calls, writes atomic.Int32
	c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("expected generation")
		}
		if n, err := io.Copy(io.Discard, r.Body); n == 0 || err != nil {
			t.Error("missing POST body", err)
		}
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	pool, err := NewKeyPool(fixtureKey, []string{testSecondary})
	if err != nil {
		t.Fatal(err)
	}
	c.KeyPool = pool
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				writes.Add(1)
			}
		},
	})
	p, err := c.Plan(ctx, Task{Files: map[string]string{"a": "b"}})
	unknownPost(t, err, errTransport)
	if p != (Plan{}) || calls.Load() != 1 || writes.Load() != 1 || pool.Health().Switches != 0 {
		t.Fatal("adopted output, broke tracing or repeated generation")
	}
}

func TestUncertainResultCancellationOrTimeout(t *testing.T) {
	for _, cancelAfterWrite := range []bool{false, true} {
		t.Run(fmt.Sprint("cancel=", cancelAfterWrite), func(t *testing.T) {
			var calls atomic.Int32
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
				if n, err := io.Copy(io.Discard, r.Body); n == 0 || err != nil {
					t.Error("request was not sent", err)
				}
				calls.Add(1)
				if cancelAfterWrite {
					cancel()
				}
				select {
				case <-r.Context().Done():
				case <-release:
				}
			})
			var cause error = context.Canceled
			if !cancelAfterWrite {
				// Bound only the client. The caller is still active and must not
				// mistake a post-write client timeout for a transient dial failure.
				c.HTTPClient.Timeout = 650 * time.Millisecond
				cause = context.DeadlineExceeded
			}
			result, err := c.Propose(ctx, Task{Files: map[string]string{"a": "b"}})
			unknownPost(t, err, cause)
			if calls.Load() != 1 || result.Changes != nil || result.Usage != (Usage{}) {
				t.Fatal("unreliable dispatch or output")
			}
			cancel()
			_, err = c.Plan(ctx, Task{Files: map[string]string{"a": "b"}})
			if !errors.Is(err, context.Canceled) || UncertainResult(err) || calls.Load() != 1 {
				t.Fatal("pre-dispatch cancellation classified as sent", err)
			}
		})
	}
}

func TestUncertainResultReadBoundary(t *testing.T) {
	complete := goalBody(`{"advice":"private-reply"}`)
	rows := []struct {
		name    string
		payload string
		missing int
		cause   error
		usage   Usage
	}{
		{"incomplete envelope", `{"choices":[{"message":{"content":"private-reply`, 20, errTransport, Usage{}},
		{"unexpected EOF after usage", complete, 12, errTransport, Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}},
		{"over limit", strings.Repeat("x", maxResponse+1), 0, errTooLarge, Usage{}},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Length", strconv.Itoa(len(tc.payload)+tc.missing))
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.payload)
			})
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
			unknownPost(t, err, tc.cause)
			if p.Advice != "" || p.Usage != tc.usage {
				t.Fatalf("untrusted content acted on or lost counters %+v", p)
			}
		})
	}
}

func TestUncertainResultNeverRoutesPreflightOrGET(t *testing.T) {
	// A closed listener fails before the POST is sent.
	s := testhttp.New(t, http.NotFound)
	c := &Client{BaseURL: s.URL + "/private-path", Model: "test", HTTPClient: s.Client}
	c.HTTPClient.Timeout = 5 * time.Second
	s.Close()
	task := Task{Files: map[string]string{"a": "b"}}
	_, err := c.Plan(t.Context(), task)
	if !errors.Is(err, errTransport) || UncertainResult(err) || !IsTransient(err) || strings.Contains(err.Error(), "private-path") {
		t.Fatal("pre-send connection failure", err)
	}
	ctx, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	_, err = c.Plan(ctx, task)
	if !errors.Is(err, context.DeadlineExceeded) || UncertainResult(err) || !IsTransient(err) {
		t.Fatal("expired context", err)
	}
	get := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("catalog changed verb")
		}
		w.Header().Set("Content-Length", "200")
		_, _ = io.WriteString(w, "private diagnostics")
	})
	_, err = get.Catalog(t.Context())
	if !errors.Is(err, errTransport) || UncertainResult(err) || !IsTransient(err) || strings.Contains(err.Error(), "private diagnostics") {
		t.Fatal("catalog failure treated as generation", err)
	}
	if UncertainResult(nil) || UncertainResult(context.Canceled) || UncertainResult(context.DeadlineExceeded) || UncertainResult(errTooLarge) || UncertainResult(errTransport) {
		t.Fatal("plain errors classified as sent")
	}
}

func TestUncertainResultExplicitStatusAndCompleteHTTP(t *testing.T) {
	for _, status := range []int{200, 307, 400, 401, 403, 408, 429, 500, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"advice\":\"ok\"}"}}]}`)
			})
			p, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
			if UncertainResult(err) {
				t.Fatal("explicit status or missing usage turned into network uncertainty")
			}
			if status == 200 {
				if err != nil || !p.Usage.Estimated || p.Advice != "ok" {
					t.Fatal(p, err)
				}
			} else if !errors.Is(err, statusError(status)) || IsTransient(err) != (status == 408 || status == 429 || status >= 500) {
				t.Fatal("changed status handling", err)
			}
		})
	}
}

func TestUncertainResultIndependentTracesAndWriteFailures(t *testing.T) {
	for _, sent := range []bool{false, true} {
		calls := 0
		c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
			calls++
			trace := httptrace.ContextClientTrace(r.Context())
			if calls == 1 {
				trace.WroteRequest(httptrace.WroteRequestInfo{})
				return poolReply(429, "private diagnostics")
			}
			info := httptrace.WroteRequestInfo{}
			if !sent {
				info.Err = errors.New("private diagnostics")
			}
			trace.WroteRequest(info)
			return nil, errors.New("private diagnostics")
		})
		_, err := c.Plan(t.Context(), Task{Files: map[string]string{"a": "b"}})
		if calls != 2 || c.KeyPool.Health().Switches != 1 || UncertainResult(err) != sent || IsTransient(err) == sent || !errors.Is(err, errTransport) || strings.Contains(err.Error(), "private diagnostics") {
			t.Fatal("trace leaked from previous credential", err)
		}
	}
}

func TestUncertainResultIndependentGoalPlan(t *testing.T) {
	var calls atomic.Int32
	c := uncertainClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		envelope := goalBody(goalReply)
		w.Header().Set("Content-Length", strconv.Itoa(len(envelope)+10))
		_, _ = io.WriteString(w, envelope)
	})
	draft, err := c.Decompose(t.Context(), GoalBrief{Title: "private project"})
	unknownPost(t, err, errTransport)
	if calls.Load() != 1 || draft.Estimated || len(draft.Steps) > 0 || draft.Usage != (Usage{Input: 92, Output: 12, CacheRead: 5, CacheWrite: 7}) {
		t.Fatal("lost reported usage or accepted an uncertain draft", draft)
	}
}
