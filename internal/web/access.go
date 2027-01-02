package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"forgepilot/internal/pilot"
)

type actorContext struct{}

func identity(r *http.Request) pilot.AccessEntry {
	return r.Context().Value(actorContext{}).(pilot.AccessEntry)
}

func allowTarget(w http.ResponseWriter, r *http.Request, e *pilot.Engine, allowed bool) bool {
	a := identity(r)
	if !a.Restricted() {
		return true
	}
	if !allowed {
		reply(w, http.StatusForbidden, "error", "请指定授权范围内的仓库或任务")
		return false
	}
	if _, action := accessPolicy(r); action != "" {
		if err := e.AuditAccess(a, action); err != nil {
			reply(w, http.StatusServiceUnavailable, "error", err.Error())
			return false
		}
	}
	return true
}

// Only explicitly reviewed paths can be used with a restricted credential.
func scopedPath(path, action string) bool {
	switch path {
	case "/api/access/me", "/api/events", "/api/state", "/api/tokens/history", "/api/inbox", "/api/auth/logout", "/api/auth/password",
		"/api/goals", "/api/goals/preview", "/api/goals/estimate", "/api/goals/queue", "/api/attempts", "/api/knowledge", "/api/logs", "/api/pulls", "/api/issues",
		"/api/scan", "/api/scan/preview", "/api/scan/selected", "/api/sync", "/api/tasks", "/api/tasks/bulk", "/api/tasks/bulk/preview", "/api/decide", "/api/batch":
		return true
	}
	if id, ok := strings.CutSuffix(path, "/review-retry"); ok {
		return taskDetailPath(id)
	}
	return taskDetailPath(path) || strings.HasPrefix(action, "tasks.")
}

// Exact paths and verbs intentionally default to administrator-only. Future
// endpoints must be explicitly reviewed before they are delegated.
func accessPolicy(r *http.Request) (scope, action string) {
	if r.URL.Path == "/api/inbox" && (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPost) {
		return "read", ""
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if r.URL.Path == "/api/tasks" || r.URL.Path == "/api/pulls" || r.URL.Path == "/api/issues" || taskDetailPath(r.URL.Path) {
			return "read", ""
		}
		switch r.URL.Path {
		case "/api/access/me", "/api/state", "/api/tokens/history", "/api/events", "/api/goals", "/api/metrics":
			return "read", ""
		case "/api/knowledge", "/api/attempts", "/api/logs":
			return "operator", ""
		}
	}
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/auth/logout", "/api/auth/password":
			return "read", ""
		case "/api/goals/plan/preview", "/api/goals/plan", "/api/goals/plan/lookup", "/api/goals/plan/replay":
			// The engine saves the paid call and its audit event together.
			return "admin", ""
		// Bulk commits audit once inside the same state transaction as
		// admission, after all rows and their repository grants are checked.
		case "/api/goals/preview", "/api/goals/estimate", "/api/goals/queue", "/api/tasks/bulk/preview", "/api/tasks/bulk", "/api/scan/selected":
			return "operator", ""
		case "/api/scan/preview":
			return "operator", "scan.preview"
		case "/api/tasks", "/api/batch", "/api/goals", "/api/pause", "/api/sync", "/api/scan":
			return "operator", strings.TrimPrefix(r.URL.Path, "/api/")
		case "/api/decide":
			return "approver", "decide"
		case "/api/settings":
			return "admin", "settings"
		case "/api/settings/impact":
			return "admin", ""
		case "/api/schedules":
			return "admin", "schedules"
		case "/api/knowledge":
			return "admin", "knowledge"
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/tasks/"); ok {
			id, action, found := strings.Cut(rest, "/")
			if found && id != "" && id != "." && id != ".." {
				switch action {
				case "review-retry":
					return "operator", "" // audit is atomic with the one-shot decision
				case "cancel", "retry", "prioritize", "archive", "restore", "pause", "resume", "labels":
					return "operator", "tasks." + action
				}
			}
		}
	}
	return "admin", ""
}

func authorize(w http.ResponseWriter, r *http.Request, e *pilot.Engine, root string, limits *requestLimits) bool {
	if publicAccountRequest(r) {
		if len(r.Header.Values("Authorization")) != 0 {
			reply(w, 400, "error", "登录和激活请求不能同时携带访问凭据")
			return false
		}
		return limits.allow(w, limits.passwords, "peer:"+peerIP(r), 20, true)
	}
	actor := pilot.AdminEntry()
	if root == "" && len(r.Header.Values("Authorization")) != 0 {
		// A previously delegated credential must not silently become an
		// administrator when a local demo is restarted without a root key.
		reply(w, 401, "error", "本地演示未启用令牌登录，请清除已保存的登录信息并刷新")
		return false
	}
	if root != "" {
		peer := peerIP(r)
		if !limits.allow(w, limits.failed, peer, 20, false) {
			return false
		}
		reject := func() bool {
			if limits.allow(w, limits.failed, peer, 20, true) {
				reply(w, 401, "error", "请输入有效访问令牌")
			}
			return false
		}
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 {
			return reject()
		}
		if subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+root)) != 1 {
			raw, ok := strings.CutPrefix(auth[0], "Bearer ")
			delegated, valid := e.AuthenticateToken(raw)
			if !ok || !valid {
				return reject()
			}
			actor = delegated
		}
	}
	scope, action := accessPolicy(r)
	if actor.Role != "admin" && scope != "read" && actor.Role != scope || actor.Restricted() && !scopedPath(r.URL.Path, action) {
		reply(w, 403, "error", "当前角色无权执行此操作")
		return false
	}
	if r.Method == http.MethodPost && !limits.allow(w, limits.writes, actor.ID, 120, true) {
		return false
	}
	// Scoped writes are audited after their target has been authorized.
	if action != "" && !actor.Restricted() {
		if err := e.AuditAccess(actor, action); err != nil {
			reply(w, http.StatusServiceUnavailable, "error", err.Error())
			return false
		}
	}
	*r = *r.WithContext(context.WithValue(r.Context(), actorContext{}, actor))
	return true
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func accessRoutes(mux *http.ServeMux, e *pilot.Engine, root string) {
	mux.HandleFunc("GET /api/access/me", func(w http.ResponseWriter, r *http.Request) {
		actor := r.Context().Value(actorContext{}).(pilot.AccessEntry)
		out := map[string]any{"id": actor.ID, "name": actor.Name, "role": actor.Role, "managed": root != ""}
		out["scope"] = actor.Scope
		if actor.IsSession() {
			out["username"], out["session"] = actor.Username, true
		}
		if actor.Restricted() {
			out["repositories"] = append([]string{}, actor.Repositories...)
		}
		if !actor.Expires.IsZero() {
			out["expires_at"] = actor.Expires
		}
		send(w, out)
	})
	mux.HandleFunc("GET /api/access", func(w http.ResponseWriter, r *http.Request) {
		tokens, audit := e.AccessList()
		send(w, map[string]any{"managed": root != "", "tokens": tokens, "audit": audit, "repositories": e.GrantableRepositories()})
	})
	mux.HandleFunc("POST /api/access/tokens", func(w http.ResponseWriter, r *http.Request) {
		if root == "" {
			reply(w, 409, "error", "请先在服务器设置管理员访问令牌并重启")
			return
		}
		var p struct {
			Name, Role   string
			Days         int
			Repositories json.RawMessage `json:"repositories"`
		}
		if !decode(w, r, &p) {
			return
		}
		if strings.Contains(p.Name, root) {
			reply(w, 400, "error", "名称中不能包含管理员凭据")
			return
		}
		var names []string
		if p.Repositories != nil && (json.Unmarshal(p.Repositories, &names) != nil || len(names) == 0) {
			reply(w, 400, "error", "仓库范围不能为空，请至少选择一个仓库")
			return
		}
		raw, entry, err := e.MintForRepos(p.Name, p.Role, p.Days, names)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		send(w, map[string]any{"token": raw, "entry": entry})
	})
	mux.HandleFunc("POST /api/access/tokens/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		if !decode(w, r, &struct{}{}) {
			return
		}
		if err := e.RevokeToken(r.PathValue("id")); err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		reply(w, 200, "message", "令牌已撤销")
	})
}
