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
	for _, mode := range []string{"disconnect", "truncated", "fallback", "cancel", "shutdown", "usage", "partial-usage",
		"ambiguous", "ambiguous-unmetered", "conflicting-tokens", "503-truncated", "503-metered", "429-oversized"} {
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
				if mode == "conflicting-tokens" {
					_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"simulated-private-reply"}}],"usage":{"prompt_tokens":150000,"prompt_tokens":1,"completion_tokens":20}}`)
					return
				}
				if mode == "ambiguous" || mode == "ambiguous-unmetered" {
					// This HTTP transaction completes normally. Its contradictory
					// completion signals cannot authorize edits or another paid call.
					usage := ""
					if mode == "ambiguous" {
						usage = `"usage":{"prompt_tokens":320,"completion_tokens":20},`
					}
					_, _ = io.WriteString(w, "{"+usage+`"choices":[{"finish_reason":"length","finish_reason":"stop","message":{"content":"simulated-private-reply"}}]}`)
					return
				}
				if mode == "429-oversized" {
					w.WriteHeader(http.StatusTooManyRequests)
					// Even a well-formed prefix cannot settle an overlong reply.
					_, _ = io.WriteString(w, `{"error":"simulated-private-reply","usage":{"prompt_tokens":320,"completion_tokens":20}}`+strings.Repeat(" ", 256<<10))
					return
				}
				w.Header().Set("Content-Length", "4096")
				if mode == "503-truncated" || mode == "503-metered" {
					w.WriteHeader(http.StatusServiceUnavailable)
					if mode == "503-metered" {
						_, _ = io.WriteString(w, `{"error":"simulated-private-reply","usage":{"prompt_tokens":320,"completion_tokens":20}}`)
					} else {
						_, _ = io.WriteString(w, `{"error":"simulated-private-reply","usage":`)
					}
					return
				}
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
			metered := mode == "usage" || mode == "ambiguous" || mode == "503-metered"
			if rec.Estimated == metered || rec.Fallback != (mode == "fallback") || rec.Status != "failed" || rec.Model != writer.profile.Model {
				t.Fatal("incorrect interrupted record", rec)
			}
			want := writer.callEstimate()
			if metered {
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
			if mode == "conflicting-tokens" {
				want = .15002
				if rec.Usage.Input != 150000 || rec.Usage.Output != 20 || !strings.Contains(current.Error, "估算") {
					t.Fatal("charged a conflicting total as confirmed", rec)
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
			if mode == "disconnect" || mode == "ambiguous" || mode == "429-oversized" || mode == "503-truncated" {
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

func TestLegacyModelInterruptionWarning(t *testing.T) {
	task := Task{Calls: []CallRecord{{Status: "failed"}}, Error: "模型请求已发送但未能完整接收响应，按已收到的用量计入 $0.000340。"}
	if !task.interruptedCall() {
		t.Fatal("older billing warning would be sent as technical feedback")
	}
}
