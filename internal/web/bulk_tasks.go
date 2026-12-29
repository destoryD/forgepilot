package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"forgepilot/internal/pilot"
)

func bulkTaskRoutes(mux *http.ServeMux, e *pilot.Engine) {
	bind := func(path string, preview bool) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			var req pilot.BulkTaskRequest
			if !decode(w, r, &req) {
				return
			}
			result, err := e.BulkTasks(identity(r), req, preview)
			if err != nil {
				status := http.StatusConflict
				switch {
				case errors.Is(err, pilot.ErrBulkForbidden):
					status = http.StatusForbidden
				case errors.Is(err, pilot.ErrBulkFormat):
					status = http.StatusBadRequest
				case errors.Is(err, pilot.ErrBulkUnavailable):
					status = http.StatusServiceUnavailable
				}
				reply(w, status, "error", err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			json.NewEncoder(w).Encode(result)
		})
	}
	bind("/api/tasks/bulk/preview", true)
	bind("/api/tasks/bulk", false)
}
