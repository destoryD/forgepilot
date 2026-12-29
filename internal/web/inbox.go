package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"forgepilot/internal/pilot"
)

// These routes operate exclusively on the authenticated user's private
// preferences. The regular dashboard already contains all shared events.
func inboxRoutes(mux *http.ServeMux, e *pilot.Engine) {
	serve := func(w http.ResponseWriter, r *http.Request) {
		actor, ok := r.Context().Value(actorContext{}).(pilot.AccessEntry)
		if !ok {
			reply(w, http.StatusUnauthorized, "error", "请重新登录")
			return
		}
		var p pilot.InboxPreference
		var err error
		if r.Method == http.MethodPost {
			var change pilot.InboxChange
			if !decode(w, r, &change) {
				return
			}
			p, err = e.UpdateInbox(actor, change)
		} else {
			p, err = e.Inbox(actor)
		}
		if err != nil {
			code := http.StatusConflict
			if errors.Is(err, pilot.ErrInboxIdentity) {
				code = http.StatusUnauthorized
			}
			if errors.Is(err, pilot.ErrInboxStorage) {
				code = http.StatusServiceUnavailable
			}
			reply(w, code, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(p)
	}
	mux.HandleFunc("GET /api/inbox", serve)
	mux.HandleFunc("POST /api/inbox", serve)
}
