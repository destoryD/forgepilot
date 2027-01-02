package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"forgepilot/internal/pilot"
)

// Limit the read grant to task IDs, leaving future named subroutes protected.
func taskDetailPath(path string) bool {
	id, ok := strings.CutPrefix(path, "/api/tasks/")
	return ok && len(id) == 16 && strings.Trim(id, "0123456789abcdef") == ""
}

func queryParams(r *http.Request, keys ...string) (url.Values, bool) {
	if len(r.URL.RawQuery) > 4096 {
		return nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for k, v := range q {
		if !slices.Contains(keys, k) || len(v) != 1 || v[0] == "" || !utf8.ValidString(v[0]) {
			return nil, false
		}
	}
	return q, true
}

func writeTaskView(w http.ResponseWriter, v pilot.TaskView, err error) {
	switch {
	case errors.Is(err, pilot.ErrLogBusy):
		w.Header().Set("Retry-After", "1")
		reply(w, 429, "error", err.Error())
	case errors.Is(err, pilot.ErrInvalidTaskQuery), errors.Is(err, pilot.ErrInvalidLogQuery):
		reply(w, 400, "error", err.Error())
	case errors.Is(err, pilot.ErrNoTask):
		reply(w, 404, "error", err.Error())
	case errors.Is(err, pilot.ErrAccountCredentials):
		reply(w, 401, "error", "登录状态已变化，请重新登录")
	case errors.Is(err, pilot.ErrStaleTaskCursor):
		reply(w, 409, "error", err.Error())
	case err != nil:
		reply(w, 500, "error", "状态不可用")
	default:
		w.Header().Set("ETag", v.ETag)
		w.Header().Set("X-State-Tag", v.StateTag)
		if v.Body == nil {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(v.Body)
	}
}

func queryLimit(q url.Values) (int, bool) {
	if !q.Has("limit") {
		return 0, true
	}
	n, err := strconv.Atoi(q.Get("limit"))
	return n, err == nil && n > 0 && strconv.Itoa(n) == q.Get("limit")
}

func linkQueryHandler(query func(pilot.AccessEntry, pilot.LinkQuery, string) (pilot.TaskView, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, ok := queryParams(r, "repo", "status", "q", "archived", "limit", "cursor")
		n, valid := queryLimit(q)
		if !ok || !valid {
			reply(w, 400, "error", pilot.ErrInvalidTaskQuery.Error())
			return
		}
		view, err := query(identity(r), pilot.LinkQuery{
			Repo: q.Get("repo"), Status: q.Get("status"), Q: q.Get("q"), Archived: q.Get("archived"), Cursor: q.Get("cursor"), Limit: n,
		}, r.Header.Get("If-None-Match"))
		writeTaskView(w, view, err)
	}
}

func taskQueryRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/pulls", linkQueryHandler(e.QueryPulls))
	mux.HandleFunc("GET /api/issues", linkQueryHandler(e.QueryIssues))
	mux.HandleFunc("GET /api/logs", func(w http.ResponseWriter, r *http.Request) {
		q, ok := queryParams(r, "repo", "task", "agent", "kind", "q", "limit", "cursor")
		n, valid := queryLimit(q)
		if !ok || !valid {
			reply(w, 400, "error", pilot.ErrInvalidLogQuery.Error())
			return
		}
		view, err := e.QueryLogs(r.Context(), identity(r), pilot.LogQuery{
			Repo: q.Get("repo"), Task: q.Get("task"), Agent: q.Get("agent"), Kind: q.Get("kind"), Q: q.Get("q"), Cursor: q.Get("cursor"), Limit: n,
		}, r.Header.Get("If-None-Match"))
		writeTaskView(w, view, err)
	})
	mux.HandleFunc("GET /api/tokens/history", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			reply(w, 400, "error", pilot.ErrInvalidTaskQuery.Error())
			return
		}
		writeEncodedView(w, r, false, func(prior string) (pilot.TaskView, error) {
			return e.TokenHistoryView(identity(r), prior)
		})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		q, ok := queryParams(r, "view", "goal")
		view := q.Get("view")
		// ParseQuery skips empty components. Never let an incomplete scoped
		// request fall through to the full state or unrestricted usage view.
		if !ok || q.Has("goal") && view != "usage" || r.URL.ForceQuery ||
			r.URL.RawQuery != "" && strings.Count(r.URL.RawQuery, "&")+1 != len(q) {
			reply(w, 400, "error", pilot.ErrInvalidTaskQuery.Error())
			return
		}
		if view == "token_today" || view == "token_month" {
			read := e.TokenTodayView
			if view == "token_month" {
				read = e.TokenMonthView
			}
			v, err := read(identity(r), r.Header.Get("If-None-Match"))
			writeTaskView(w, v, err)
			return
		}
		if view == "summary" || view == "report" || view == "usage" {
			writeEncodedView(w, r, view == "summary", func(prior string) (pilot.TaskView, error) {
				if q.Has("goal") {
					return e.GoalUsageView(identity(r), q.Get("goal"), prior)
				}
				return e.StateView(identity(r), view, prior)
			})
			return
		}
		v, err := e.StateView(identity(r), view, r.Header.Get("If-None-Match"))
		writeTaskView(w, v, err)
	})
	mux.HandleFunc("GET /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !taskDetailPath(r.URL.Path) {
			reply(w, 404, "error", pilot.ErrNoTask.Error())
			return
		}
		if _, ok := queryParams(r); !ok {
			reply(w, 400, "error", pilot.ErrInvalidTaskQuery.Error())
			return
		}
		v, err := e.TaskDetail(identity(r), r.PathValue("id"), r.Header.Get("If-None-Match"))
		writeTaskView(w, v, err)
	})
	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		q, ok := queryParams(r, "repo", "source", "status", "label", "q", "archived", "paused", "sort", "limit", "cursor")
		limit, valid := queryLimit(q)
		if !ok || !valid {
			reply(w, 400, "error", pilot.ErrInvalidTaskQuery.Error())
			return
		}
		query := pilot.TaskQuery{
			Repo: q.Get("repo"), Source: q.Get("source"), Status: q.Get("status"), Label: q.Get("label"), Q: q.Get("q"),
			Archived: q.Get("archived"), Paused: q.Get("paused"), Sort: q.Get("sort"), Limit: limit, Cursor: q.Get("cursor"),
		}
		v, err := e.QueryTasks(identity(r), query, r.Header.Get("If-None-Match"))
		writeTaskView(w, v, err)
	})
}
