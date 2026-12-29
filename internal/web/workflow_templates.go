package web

import (
	"encoding/json"
	"net/http"

	"forgepilot/internal/pilot"
)

// Both paths use the admin-only default access policy. Preview performs no
// settings transaction and does not append a write to the access log.
func workflowTemplateRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/workflows/templates", func(w http.ResponseWriter, r *http.Request) {
		templates, sources := pilot.WorkflowTemplates()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"templates": templates, "sources": sources})
	})
	mux.HandleFunc("POST /api/workflows/preview", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.WorkflowPreviewRequest
		if !decode(w, r, &req) {
			return
		}
		result, err := e.PreviewWorkflow(req)
		if err != nil {
			reply(w, http.StatusConflict, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(result)
	})
}
