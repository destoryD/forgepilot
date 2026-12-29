package web

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"forgepilot/internal/pilot"
)

// The anonymous surface is restricted to two exact method and path pairs.
// Never install an actor in the request context for password authentication.
func publicAccountRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && (r.URL.Path == "/api/auth/login" || r.URL.Path == "/api/auth/activate")
}

func accountError(w http.ResponseWriter, err error, authenticated bool) {
	switch {
	case errors.Is(err, pilot.ErrAccountBusy):
		w.Header().Set("Retry-After", "2")
		reply(w, 429, "error", "登录服务繁忙，请稍后再试")
	case errors.Is(err, pilot.ErrAccountStorage):
		reply(w, 503, "error", "账户存储不可用，请联系管理员检查数据卷")
	case errors.Is(err, pilot.ErrAccountCredentials):
		if authenticated {
			reply(w, 409, "error", "当前密码不正确或会话已过期")
		} else {
			reply(w, 401, "error", "账户凭据无效或已过期")
		}
	default:
		reply(w, 409, "error", err.Error())
	}
}

// Always require explicit scope "all" to grant present and future repositories.
// Reject null, empty or mistyped lists instead of silently widening access.
func readAccount(w http.ResponseWriter, r *http.Request, root string) (pilot.AccountInput, string, bool) {
	var req struct {
		Revision     string          `json:"revision"`
		Username     string          `json:"username"`
		Name         string          `json:"name"`
		Role         string          `json:"role"`
		Scope        string          `json:"scope"`
		Repositories json.RawMessage `json:"repositories"`
	}
	if !decode(w, r, &req) {
		return pilot.AccountInput{}, "", false
	}
	if root == "" || strings.Contains(req.Name, root) || strings.Contains(req.Username, root) {
		reply(w, 400, "error", "账户信息中不能包含管理员凭据")
		return pilot.AccountInput{}, "", false
	}
	input := pilot.AccountInput{Username: req.Username, Name: req.Name, Role: req.Role}
	if req.Repositories == nil {
		if req.Scope != "all" {
			reply(w, 400, "error", "请明确选择全部仓库或指定仓库")
			return pilot.AccountInput{}, "", false
		}
	} else {
		if req.Scope != "" && req.Scope != "selected" {
			reply(w, 400, "error", "仓库范围与列表不匹配")
			return pilot.AccountInput{}, "", false
		}
		var names []string
		if json.Unmarshal(req.Repositories, &names) != nil || len(names) == 0 {
			reply(w, 400, "error", "指定仓库范围时请至少选择一个仓库")
			return pilot.AccountInput{}, "", false
		}
		input.Repositories = &names
	}
	return input, req.Revision, true
}

type managedAccount struct {
	pilot.AccountInfo
	EditTag string `json:"revision"`
}

func adminAccount(a pilot.AccountInfo) managedAccount {
	return managedAccount{AccountInfo: a, EditTag: a.Revision}
}

func userRoutes(mux *http.ServeMux, e *pilot.Engine, root string, limits *requestLimits) {
	enabled := func(w http.ResponseWriter) bool {
		if root != "" {
			return true
		}
		reply(w, 409, "error", "请先在服务器设置管理员访问令牌并重启")
		return false
	}
	mux.HandleFunc("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		if !enabled(w) {
			return
		}
		accounts := e.AccountList()
		users := make([]managedAccount, len(accounts))
		for i, a := range accounts {
			users[i] = adminAccount(a)
		}
		send(w, map[string]any{"managed": true, "users": users, "repositories": e.GrantableRepositories()})
	})
	mux.HandleFunc("POST /api/users", func(w http.ResponseWriter, r *http.Request) {
		if !enabled(w) {
			return
		}
		input, revision, ok := readAccount(w, r, root)
		if !ok {
			return
		}
		if revision != "" {
			reply(w, 400, "error", "创建账户时不能指定版本")
			return
		}
		code, user, err := e.InviteAccount(input)
		if err != nil {
			accountError(w, err, true)
			return
		}
		send(w, map[string]any{"user": adminAccount(user), "invite_code": code})
	})
	mux.HandleFunc("POST /api/users/{id}/update", func(w http.ResponseWriter, r *http.Request) {
		if !enabled(w) {
			return
		}
		input, revision, ok := readAccount(w, r, root)
		if !ok {
			return
		}
		user, err := e.UpdateAccount(r.PathValue("id"), revision, input)
		if err != nil {
			accountError(w, err, true)
			return
		}
		send(w, map[string]any{"user": adminAccount(user)})
	})
	mux.HandleFunc("POST /api/users/{id}/reset", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Revision string `json:"revision"`
		}
		if !enabled(w) || !decode(w, r, &req) {
			return
		}
		code, user, err := e.ResetAccount(r.PathValue("id"), req.Revision)
		if err != nil {
			accountError(w, err, true)
			return
		}
		send(w, map[string]any{"user": adminAccount(user), "invite_code": code})
	})
	mux.HandleFunc("POST /api/users/{id}/disable", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Revision string `json:"revision"`
		}
		if !enabled(w) || !decode(w, r, &req) {
			return
		}
		if err := e.DisableAccount(r.PathValue("id"), req.Revision); err != nil {
			accountError(w, err, true)
			return
		}
		reply(w, 200, "message", "账户已停用，密码、邀请和会话已失效")
	})
	mux.HandleFunc("POST /api/auth/activate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code     string `json:"invite_code"`
			Password string `json:"password"`
		}
		if !enabled(w) || !decode(w, r, &req) {
			return
		}
		if err := e.ActivateAccount(req.Code, req.Password); err != nil {
			accountError(w, err, false)
			return
		}
		reply(w, 200, "message", "账户已激活，请用用户名和密码登录")
	})
	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !enabled(w) || !decode(w, r, &req) {
			return
		}
		// Limit the same account even across different direct peers. Unknown names
		// use the same bounded counters and response as known names.
		digest := sha256.Sum256([]byte(req.Username))
		if !limits.allow(w, limits.passwords, "account:"+string(digest[:]), 10, true) {
			return
		}
		session, actor, err := e.LoginAccount(req.Username, req.Password)
		if err != nil {
			accountError(w, err, false)
			return
		}
		send(w, map[string]any{"session": session, "expires_at": actor.Expires})
	})
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		actor := identity(r)
		if !actor.IsSession() {
			reply(w, 403, "error", "该操作仅适用于已登录的用户账户")
			return
		}
		var req struct {
			All bool `json:"all"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := e.LogoutAccount(actor, req.All); err != nil {
			accountError(w, err, true)
			return
		}
		reply(w, 200, "message", "会话已结束")
	})
	mux.HandleFunc("POST /api/auth/password", func(w http.ResponseWriter, r *http.Request) {
		actor := identity(r)
		if !actor.IsSession() {
			reply(w, 403, "error", "该操作仅适用于已登录的用户账户")
			return
		}
		if !limits.allow(w, limits.passwords, "change:"+actor.ID, 10, true) {
			return
		}
		var req struct {
			Current  string `json:"current_password"`
			Password string `json:"password"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := e.ChangeAccountPassword(actor, req.Current, req.Password); err != nil {
			accountError(w, err, true)
			return
		}
		reply(w, 200, "message", "密码已更改，所有会话已结束，请重新登录")
	})
}
