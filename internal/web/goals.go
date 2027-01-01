package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"forgepilot/internal/pilot"
)

func goalRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("POST /api/goals/plan/lookup", func(w http.ResponseWriter, r *http.Request) {
		var input pilot.PlanInput
		if !decode(w, r, &input) {
			return
		}
		result, err := e.LookupPlan(input)
		if err != nil {
			reply(w, 404, "error", err.Error())
			return
		}
		send(w, result)
	})
	mux.HandleFunc("POST /api/goals/plan/preview", func(w http.ResponseWriter, r *http.Request) {
		var input pilot.PlanInput
		if !decode(w, r, &input) {
			return
		}
		result, err := e.PreviewPlan(input)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		send(w, result)
	})
	mux.HandleFunc("POST /api/goals/plan", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.PlanRequest
		if !decode(w, r, &req) {
			return
		}
		result, err := e.DecomposeGoal(r.Context(), req)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		send(w, result)
	})
	mux.HandleFunc("GET /api/goals/plan/history", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"plans": e.PlanHistory()})
	})
	mux.HandleFunc("POST /api/goals/preview", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.OutlineRequest
		if !decode(w, r, &req) {
			return
		}
		if !allowTarget(w, r, e, identity(r).AllowsRepo(req.Repo)) {
			return
		}
		result, err := e.PreviewOutline(req)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(result)
	})
	mux.HandleFunc("GET /api/goals", func(w http.ResponseWriter, r *http.Request) {
		prior := r.Header.Get("If-None-Match")
		if r.URL.RawQuery == "" && !r.URL.ForceQuery {
			view, err := e.GoalView(identity(r), prior)
			writeTaskView(w, view, err)
			return
		}
		q, ok := queryParams(r, "view", "focus")
		if !ok || q.Get("view") != "summary" || strings.Count(r.URL.RawQuery, "&")+1 != len(q) {
			reply(w, http.StatusBadRequest, "error", "目标查询参数无效")
			return
		}
		view, err := e.GoalSummaryView(identity(r), q.Get("focus"), prior)
		writeTaskView(w, view, err)
	})
	mux.HandleFunc("POST /api/goals", func(w http.ResponseWriter, r *http.Request) {
		var plan pilot.GoalRequest
		if !decode(w, r, &plan) {
			return
		}
		if !allowTarget(w, r, e, identity(r).AllowsRepo(plan.Repo)) {
			return
		}
		id, created, err := e.CreateGoal(plan)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"id": id, "created": created})
	})
}
