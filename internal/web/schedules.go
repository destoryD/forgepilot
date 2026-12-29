package web

import (
	"encoding/json"
	"net/http"

	"forgepilot/internal/pilot"
)

func scheduleRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/schedules", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(e.ScheduleBoard())
	})
	mux.HandleFunc("POST /api/schedules", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.ScheduleCommand
		if !decode(w, r, &req) {
			return
		}
		id, err := e.UpdateSchedule(req)
		if err != nil {
			reply(w, http.StatusConflict, "error", err.Error())
			return
		}
		reply(w, http.StatusOK, "id", id)
	})
}
