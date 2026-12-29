package web

import (
	"errors"
	"net/http"
	"strings"

	"forgepilot/internal/pilot"
)

// Both routes are admin-only. Listing is local even when a prior check
// expired. The explicit POST accepts a deployment ID, never a URL or key.
func providerRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/providers", func(w http.ResponseWriter, r *http.Request) {
		send(w, e.ProviderOverview())
	})
	mux.HandleFunc("POST /api/providers/check", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Provider == "" || strings.TrimSpace(req.Provider) != req.Provider {
			reply(w, 400, "error", "请填写服务商 ID，默认服务商为 default")
			return
		}
		result, err := e.CheckProvider(r.Context(), req.Provider)
		switch {
		case err == nil:
			send(w, result)
		case errors.Is(err, pilot.ErrProviderUnknown):
			reply(w, 404, "error", pilot.ErrProviderUnknown.Error())
		case errors.Is(err, pilot.ErrProviderDemo):
			reply(w, 409, "error", pilot.ErrProviderDemo.Error())
		case errors.Is(err, pilot.ErrProviderBusy):
			reply(w, 409, "error", pilot.ErrProviderBusy.Error())
		case errors.Is(err, pilot.ErrProviderCooldown):
			w.Header().Set("Retry-After", "30")
			reply(w, 429, "error", pilot.ErrProviderCooldown.Error())
		default:
			reply(w, 503, "error", "模型目录检查暂时不可用")
		}
	})
}
