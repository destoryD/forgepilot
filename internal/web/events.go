package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"forgepilot/internal/pilot"
)

func events(e *pilot.Engine) http.HandlerFunc {
	slots := make(chan struct{}, 64)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "text/event-stream")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "15")
			reply(w, 429, "error", "实时连接已满，请使用状态接口")
			return
		}
		actor := r.Context().Value(actorContext{}).(pilot.AccessEntry)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no")
		flush := http.NewResponseController(w).Flush
		// A finite lifetime bounds slow readers even behind buffering proxies.
		limit := time.NewTimer(90 * time.Second)
		tick := time.NewTicker(12 * time.Second)
		defer limit.Stop()
		defer tick.Stop()
		last := ""
		for r.Context().Err() == nil {
			tag, next := e.Changes()
			tag = actor.ViewTag(tag)
			if actor.Role != "admin" {
				entry, ok := e.AuthenticateToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
				if !ok || entry.ID != actor.ID {
					_, _ = fmt.Fprint(w, "event: expired\ndata: logout\n\n")
					_ = flush()
					return
				}
			}
			if tag != last {
				if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", tag); err != nil || flush() != nil {
					return
				}
				last = tag
			}
			select {
			case <-r.Context().Done():
				return
			case <-limit.C:
				return
			case <-tick.C:
				if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil || flush() != nil {
					return
				}
			case <-next:
				// Collapse bursts from parallel agent results in the same scheduler tick.
				select {
				case <-r.Context().Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
	}
}
