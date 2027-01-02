package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"forgepilot/internal/pilot"
)

func goalRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("POST /api/goals/queue", func(w http.ResponseWriter, r *http.Request) {
		var req pilot.GoalQueueRequest
		if !decode(w, r, &req) {
			return
		}
		// Recheck the actor, goal and every selected step under the queue
		// lock. The engine commits one audit event with the whole change.
		updated, err := e.UpdateGoalQueue(identity(r), req)
		switch {
		case errors.Is(err, pilot.ErrAccountCredentials):
			reply(w, http.StatusUnauthorized, "error", "登录状态已变化，请重新登录")
		case errors.Is(err, pilot.ErrGoalQueueForbidden):
			reply(w, http.StatusForbidden, "error", pilot.ErrGoalQueueForbidden.Error())
		case errors.Is(err, pilot.ErrGoalQueueFormat):
			reply(w, http.StatusBadRequest, "error", pilot.ErrGoalQueueFormat.Error())
		case errors.Is(err, pilot.ErrGoalQueueUnavailable):
			reply(w, http.StatusServiceUnavailable, "error", pilot.ErrGoalQueueUnavailable.Error())
		case err != nil:
			reply(w, http.StatusConflict, "error", err.Error())
		default:
			send(w, map[string]any{"updated": updated, "message": fmt.Sprintf("已更新 %d 个排队步骤", updated)})
		}
	})
	mux.HandleFunc("POST /api/goals/plan/replay", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			pilot.PlanInput
			Key string `json:"idempotency_key"`
		}
		if !decode(w, r, &input) {
			return
		}
		result, err := e.LookupPlanByKey(input.PlanInput, input.Key)
		if errors.Is(err, pilot.ErrPlanLookupKey) {
			reply(w, http.StatusBadRequest, "error", err.Error())
			return
		}
		if err != nil {
			reply(w, http.StatusNotFound, "error", err.Error())
			return
		}
		send(w, result)
	})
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
			body := map[string]string{"error": err.Error()}
			if code := pilot.PlanRejectionCode(err); code != "" {
				body["rejection"] = code
			}
			replyFields(w, 409, body)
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
	mux.HandleFunc("POST /api/goals/estimate", goalSubmission(e, true))
	mux.HandleFunc("POST /api/goals", goalSubmission(e, false))
}

var goalPreviewID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Estimates use the final edited plan, including the same branch check and
// repository scope as creation. Neither confirmation field is goal content.
func goalSubmission(e *pilot.Engine, estimate bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var plan struct {
			pilot.GoalRequest
			ExpectedBase json.RawMessage `json:"expected_base"`
			PreviewID    json.RawMessage `json:"preview_id"`
		}
		if !decode(w, r, &plan) {
			return
		}
		if !allowTarget(w, r, e, identity(r).AllowsRepo(plan.Repo)) {
			return
		}
		var expected string
		if len(plan.ExpectedBase) > 0 && (json.Unmarshal(plan.ExpectedBase, &expected) != nil || strings.TrimSpace(expected) == "") {
			reply(w, http.StatusBadRequest, "error", "expected_base 必须为非空的基准分支名称")
			return
		}
		var preview string
		if len(plan.PreviewID) > 0 && (estimate || json.Unmarshal(plan.PreviewID, &preview) != nil || !goalPreviewID.MatchString(preview)) {
			reply(w, http.StatusBadRequest, "error", "仅创建目标时可填写有效的 preview_id")
			return
		}
		if estimate {
			result, err := e.EstimateGoal(identity(r), plan.GoalRequest, expected)
			if err != nil {
				goalSubmissionError(w, err)
				return
			}
			send(w, result)
			return
		}
		var id string
		var created bool
		var err error
		if preview != "" {
			id, created, err = e.CreateEstimatedGoal(identity(r), plan.GoalRequest, expected, preview)
		} else {
			id, created, err = e.CreateGoalAtBase(plan.GoalRequest, expected)
		}
		if err != nil {
			goalSubmissionError(w, err)
			return
		}
		send(w, map[string]any{"id": id, "created": created})
	}
}

func goalSubmissionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, pilot.ErrAccountCredentials):
		reply(w, http.StatusUnauthorized, "error", "登录状态已变化，请重新登录")
	case errors.Is(err, pilot.ErrGoalQueueForbidden):
		reply(w, http.StatusForbidden, "error", err.Error())
	case errors.Is(err, pilot.ErrGoalEstimateUnavailable):
		reply(w, http.StatusServiceUnavailable, "error", err.Error())
	default:
		reply(w, http.StatusConflict, "error", err.Error())
	}
}
