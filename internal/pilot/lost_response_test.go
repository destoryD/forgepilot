package pilot

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/testhttp"
)

func TestLostResponseStopsPaidRetries(t *testing.T) {
	for _, mode := range []string{"disconnect", "truncated", "fallback", "cancel", "shutdown", "usage", "partial-usage"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"agents":{"main":{"fallback":{"model":"standby"}}}}`)
			var calls atomic.Int32
			received := make(chan struct{}, 1)
			const partial = "simulated-private-reply"
			server := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
					t.Error("unexpected model request")
					w.WriteHeader(400)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				n := calls.Add(1)
				if mode == "fallback" && n == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if mode == "disconnect" {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				w.Header().Set("Content-Length", "4096")
				w.WriteHeader(200)
				// Valid JSON followed by an unexpected EOF at the HTTP layer.
				// Billing counters remain useful. Content cannot authorize edits.
				if mode == "usage" {
					_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":320,"completion_tokens":20},"choices":[{"message":{"content":"simulated-private-reply"}}]}`)
					return
				}
				if mode == "partial-usage" {
					_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":150000},"choices":[{"message":{"content":"simulated-private-reply"}}]}`)
					return
				}
				_, _ = io.WriteString(w, partial)
				w.(http.Flusher).Flush()
				if mode == "cancel" || mode == "shutdown" {
					select {
					case received <- struct{}{}:
					default:
					}
					select {
					case <-r.Context().Done():
					case <-time.After(4 * time.Second):
					}
				}
			})
			defer server.Close()
			e.models = &agent.Client{APIKey: "test-only", HTTPClient: server.Client}
			e.cfg.Endpoint = server.URL + "/v1"
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			sub, job, ok := e.claim(parent)
			if !ok {
				t.Fatal("claim")
			}
			done := make(chan struct{})
			go func() { defer close(done); e.work(parent, sub, job) }()
			if mode == "cancel" || mode == "shutdown" {
				select {
				case <-received:
				case <-time.After(5 * time.Second):
					t.Fatal("POST was not received")
				}
				if mode == "cancel" {
					if err := e.Action(job.ID, "cancel"); err != nil {
						t.Fatal(err)
					}
				} else {
					cancel()
				}
			}
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				t.Fatal("worker did not terminate")
			}
			current := e.find(job.ID)
			count, status := 1, "failed"
			writer := job.dispatch.route(false).writer
			if mode == "fallback" {
				count = 2
				writer = writer.fallback()
			}
			if mode == "cancel" {
				status = "cancelled"
			}
			if calls.Load() != int32(count) || len(current.Calls) != count || current.Status != status ||
				len(e.db.Inflight) != 0 || e.reserved != 0 || len(e.allowance.seats) != 0 ||
				len(f.publications) != 0 || e.step(t.Context()) {
				t.Fatal("lost response retried or not settled", current.Status, len(current.Calls), calls.Load())
			}
			if mode != "cancel" && (!current.interruptedCall() || !strings.HasPrefix(current.Error, lostResponsePrefix)) {
				t.Fatal("missing operator warning", current.Error)
			}
			rec := current.Calls[count-1]
			if rec.Estimated != (mode != "usage") || rec.Fallback != (mode == "fallback") || rec.Status != "failed" || rec.Model != writer.profile.Model {
				t.Fatal("incorrect interrupted record", rec)
			}
			want := writer.callEstimate()
			if mode == "usage" {
				want = .00034
				if rec.Usage.Input != 320 || rec.Usage.Output != 20 || strings.Contains(current.Error, "估算") {
					t.Fatal("lost confirmed counters", rec)
				}
			}
			if mode == "partial-usage" {
				want = .15
				if rec.Usage.Input != 150000 || rec.Usage.Output != 0 || !strings.Contains(current.Error, "估算") {
					t.Fatal("partial usage lost or mislabelled", rec)
				}
			}
			checkCallSpend(t, want, current.Cost, rec.Cost, e.db.Spent, e.db.RoleSpend["main"], e.db.RepoSpend[current.Repo])
			raw := callSnapshot(t, e)
			if bytes.Contains(raw, []byte(partial)) {
				t.Fatal("partial provider response persisted")
			}
			x, xf := bootCallSnapshot(t, e, raw)
			if x.step(t.Context()) || x.db.Spent != want || len(x.db.Tasks[0].Calls) != count || len(xf.requested) != 0 {
				t.Fatal("restart duplicated an interrupted call")
			}
			if mode == "disconnect" {
				if err := x.Action(job.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				if !x.step(t.Context()) || len(xf.requested) != 1 || xf.requested[0].Feedback != "" || len(xf.publications) != 1 {
					t.Fatal("manual retry lost the task or leaked billing warning")
				}
			}
		})
	}
}
