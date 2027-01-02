// Package web serves the embedded dashboard and its JSON API.
package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
)

//go:embed static/*
var content embed.FS

// A malformed explicit mode must never turn a read-only PR check into a
// normal sync that can schedule repairs. encoding/json accepts null as false.
type failedPRCheck bool

func (mode *failedPRCheck) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return fmt.Errorf("check_failed must be a boolean")
	}
	return json.Unmarshal(raw, (*bool)(mode))
}

func reply(w http.ResponseWriter, status int, key, msg string) {
	replyFields(w, status, map[string]string{key: msg})
}

func replyFields(w http.ResponseWriter, status int, body map[string]string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, failed := body["error"]; failed {
		body["code"] = errorCode(status)
		body["request_id"] = w.Header().Get("X-Request-ID")
	}
	json.NewEncoder(w).Encode(body)
}
func Handler(e *pilot.Engine, token string, webhookSecret ...string) http.Handler {
	return loggedHandler(observability.Current(), e, token, webhookSecret...)
}

func loggedHandler(logger *observability.Logger, e *pilot.Engine, token string, webhookSecret ...string) http.Handler {
	mux := http.NewServeMux()
	githubWebhookRoutes(mux, e, webhookSecret...)
	limits := newRequestLimits()
	goalRoutes(mux, e)
	workflowTemplateRoutes(mux, e)
	promptTemplateRoutes(mux, e)
	providerRoutes(mux, e)
	bulkTaskRoutes(mux, e)
	knowledgeRoutes(mux, e)
	scheduleRoutes(mux, e)
	attemptRoutes(mux, e)
	inboxRoutes(mux, e)
	accessRoutes(mux, e, token)
	userRoutes(mux, e, token, limits)
	static, _ := fs.Sub(content, "static")
	mux.Handle("GET /", http.FileServer(http.FS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, "status", "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !e.Ready() {
			reply(w, http.StatusServiceUnavailable, "status", "unavailable")
			return
		}
		reply(w, http.StatusOK, "status", "ok")
	})
	mux.HandleFunc("GET /api/metrics", metrics(e))
	// Deliberately uses the default admin-only policy, unlike /api/metrics.
	mux.HandleFunc("GET /api/runner", func(w http.ResponseWriter, r *http.Request) {
		send(w, e.RunnerStatus())
	})
	mux.HandleFunc("GET /api/allowance", func(w http.ResponseWriter, r *http.Request) {
		send(w, e.AllowanceStatus())
	})
	mux.HandleFunc("GET /api/events", events(e))
	taskQueryRoutes(mux, e)
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(e.Settings(token != ""))
	})
	mux.HandleFunc("GET /api/settings/versions/{id}", func(w http.ResponseWriter, r *http.Request) {
		preview, err := e.PreviewVersion(r.PathValue("id"))
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(preview)
	})
	mux.HandleFunc("POST /api/models", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &p) {
			return
		}
		models, err := e.ModelCatalogDetails(r.Context(), p.Provider)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(models)
	})
	mux.HandleFunc("POST /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		if !decode(w, r, &struct{}{}) {
			return
		}
		checks, err := e.Diagnose(r.Context())
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"checks": checks})
	})
	type batchInput struct {
		IDs    []string
		Action string
	}
	type approvalInput struct {
		ID, Decision, Feedback string
		ApprovalID             string `json:"approval_id"`
		OverlapRevision        string `json:"overlap_revision"`
		OverlapConfirmed       bool   `json:"overlap_confirmed"`
	}
	type syncInput struct {
		ID          string
		CheckFailed failedPRCheck `json:"check_failed,omitempty"`
	}
	type createInput struct{ Repo, Title, Description string }
	bind := func(path string, makeInput func() (any, func(*http.Request) (string, error))) {
		mux.HandleFunc("POST /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			dest, run := makeInput()
			if !decode(w, r, dest) {
				return
			}
			if actor := identity(r); actor.Restricted() {
				allowed := false
				switch p := dest.(type) {
				case *batchInput:
					allowed = e.AllowsTasks(actor, p.IDs...)
				case *approvalInput:
					allowed = e.AllowsTasks(actor, p.ID)
				case *syncInput:
					allowed = e.AllowsTasks(actor, p.ID)
				case *createInput:
					allowed = actor.AllowsRepo(p.Repo)
				default:
					if path == "tasks/{id}/review-retry" || path == "tasks/{id}/labels" || path == "tasks/{id}/{action}" {
						allowed = e.AllowsTasks(actor, r.PathValue("id"))
					}
				}
				if !allowTarget(w, r, e, allowed) {
					return
				}
			}
			msg, err := run(r)
			if err != nil {
				reply(w, 409, "error", err.Error())
				return
			}
			reply(w, 200, "message", msg)
		})
	}
	// A preview is an admin-only read. Unlike applying settings it neither
	// records a write audit event nor revokes any queued review grants.
	mux.HandleFunc("POST /api/settings/impact", func(w http.ResponseWriter, r *http.Request) {
		var p pilot.SettingsPatch
		if !decode(w, r, &p) {
			return
		}
		if p.ReviewGuard != "" || p.ConfirmRoleScopes {
			reply(w, http.StatusBadRequest, "error", "预览设置变更时请勿提交重审确认凭据或仓库范围确认")
			return
		}
		impact, err := e.PreviewSettingsImpact(p)
		if err != nil {
			reply(w, http.StatusConflict, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(impact)
	})
	bind("settings", func() (any, func(*http.Request) (string, error)) {
		var p pilot.SettingsPatch
		return &p, func(*http.Request) (string, error) {
			impact, err := e.ApplySettings(p)
			if err != nil {
				return "", err
			}
			if impact.QueuedReviews > 0 {
				return fmt.Sprintf("系统设置已保存，已撤销 %d 项排队中的单次重审授权。补丁已保留，请重新核价确认。", impact.QueuedReviews), nil
			}
			return "系统设置已保存", nil
		}
	})
	bind("config/validate", func() (any, func(*http.Request) (string, error)) {
		cfg := pilot.Defaults()
		return &cfg, func(*http.Request) (string, error) {
			if cfg.Mode != "live" {
				return "", fmt.Errorf("仅校验实仓部署配置")
			}
			return "部署配置格式已通过校验", e.ValidateConfig(cfg)
		}
	})
	bind("batch", func() (any, func(*http.Request) (string, error)) {
		var p batchInput
		return &p, func(*http.Request) (string, error) {
			if len(p.IDs) > 200 {
				return "", fmt.Errorf("每次最多操作 200 项")
			}
			return fmt.Sprintf("已更新 %d 个任务", len(p.IDs)), e.Batch(p.IDs, p.Action)
		}
	})
	bind("decide", func() (any, func(*http.Request) (string, error)) {
		var p approvalInput
		return &p, func(r *http.Request) (string, error) {
			input := pilot.OverlapConfirmation{Revision: p.OverlapRevision, Confirmed: p.OverlapConfirmed}
			return "审批结果已记录", e.DecideWithOverlap(identity(r), p.ID, p.ApprovalID, p.Decision, p.Feedback, input)
		}
	})
	bind("sync", func() (any, func(*http.Request) (string, error)) {
		var p syncInput
		return &p, func(r *http.Request) (string, error) {
			if p.ID == "" {
				return "", fmt.Errorf("缺少任务编号")
			}
			if p.CheckFailed {
				return e.SyncTaskPR(r.Context(), identity(r), p.ID)
			}
			return "已同步 GitHub 最新状态", e.SyncPRs(r.Context(), p.ID)
		}
	})
	bind("tasks", func() (any, func(*http.Request) (string, error)) {
		var p createInput
		return &p, func(*http.Request) (string, error) {
			return "任务已加入队列", e.Create(p.Repo, p.Title, p.Description)
		}
	})
	bind("tasks/{id}/labels", func() (any, func(*http.Request) (string, error)) {
		var p struct {
			Labels []string `json:"labels"`
		}
		return &p, func(r *http.Request) (string, error) {
			return "任务标签已保存", e.SetTaskLabels(r.PathValue("id"), p.Labels)
		}
	})
	bind("tasks/{id}/review-retry", func() (any, func(*http.Request) (string, error)) {
		var p pilot.ReviewRetryInput
		return &p, func(r *http.Request) (string, error) {
			return "已排队复测和独立审查，发布仍需人工批准", e.RetryReview(identity(r), r.PathValue("id"), p)
		}
	})
	bind("tasks/{id}/{action}", func() (any, func(*http.Request) (string, error)) {
		return &struct{}{}, func(r *http.Request) (string, error) {
			return "任务已更新", e.Action(r.PathValue("id"), r.PathValue("action"))
		}
	})
	mux.HandleFunc("POST /api/scan/preview", scanPreview(e))
	mux.HandleFunc("POST /api/scan/selected", scanSelected(e))
	mux.HandleFunc("POST /api/scan", directScan(e))
	mux.HandleFunc("GET /api/restore-review", func(w http.ResponseWriter, r *http.Request) {
		view := e.RestoreStatus()
		if !view.Required {
			send(w, map[string]bool{"required": false})
			return
		}
		send(w, view)
	})
	bind("restore-review", func() (any, func(*http.Request) (string, error)) {
		var input pilot.RestoreConfirmation
		return &input, func(*http.Request) (string, error) {
			return "还原记录已核对，调度仍暂停", e.ConfirmRestore(input)
		}
	})
	mux.HandleFunc("POST /api/tasks/{id}/identity/preview", func(w http.ResponseWriter, r *http.Request) {
		if !decode(w, r, &struct{}{}) {
			return
		}
		info, err := e.PreviewPullIdentity(r.Context(), r.PathValue("id"))
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		send(w, info)
	})
	bind("tasks/{id}/identity", func() (any, func(*http.Request) (string, error)) {
		var input pilot.IdentityConfirmation
		return &input, func(r *http.Request) (string, error) {
			return "已记录原 PR 数字身份", e.ConfirmPullIdentity(r.Context(), r.PathValue("id"), input)
		}
	})
	bind("pause", func() (any, func(*http.Request) (string, error)) {
		var p struct{ Paused *bool }
		return &p, func(*http.Request) (string, error) {
			if p.Paused == nil {
				return "", fmt.Errorf("缺少 paused")
			}
			return "调度状态已更新", e.Pause(*p.Paused)
		}
	})
	protected := logger.Web(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("X-API-Version", "1")
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}
			if token == "" && !pilot.IsLocal(host) {
				reply(w, 403, "error", "请使用本地地址")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(u.Host, r.Host) {
					reply(w, 403, "error", "禁止跨站请求")
					return
				}
			}
			if !authorize(w, r, e, token, limits) {
				return
			}
			if _, pattern := mux.Handler(r); pattern == "GET /" || pattern == "" {
				reply(w, 404, "error", "接口或请求方法不存在")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Route aliases share the same fixed log template and authorization.
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/"); ok {
			r = r.Clone(r.Context())
			r.URL.Path = "/api/" + rest
			r.URL.RawPath = ""
		}
		protected.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, dest any) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		reply(w, 415, "error", "请发送 JSON")
		return false
	}
	return requestObject(w, r, dest)
}
