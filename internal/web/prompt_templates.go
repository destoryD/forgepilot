package web

import (
	"encoding/json"
	"net/http"

	"forgepilot/internal/pilot"
)

// No delegated permission. This endpoint previews administrator-owned text
// from a draft policy without creating a revision, audit write or model call.
func promptTemplateRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("POST /api/agents/prompts/preview", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.PromptPreviewRequest
		if !decode(w, r, &req) {
			return
		}
		result, err := e.PreviewPrompts(req)
		if err != nil {
			reply(w, http.StatusConflict, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(result)
	})
}
