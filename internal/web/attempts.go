package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"

	"forgepilot/internal/pilot"
)

var historyID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

func attemptRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/attempts", func(w http.ResponseWriter, r *http.Request) {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 1 || len(q["id"]) != 1 || !historyID.MatchString(q.Get("id")) {
			reply(w, http.StatusBadRequest, "error", "请指定单个有效的任务编号")
			return
		}
		id, actor := q.Get("id"), identity(r)
		if !allowTarget(w, r, e, e.AllowsTasks(actor, id)) {
			return
		}
		records, ok := e.AttemptViewsFor(id, actor)
		if !ok {
			reply(w, http.StatusNotFound, "error", "任务不存在或当前部署无权查看")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"attempts": records})
	})
}
