package web

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

type scanInput struct{ Source, Repo string }

func scanPreview(e *pilot.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p scanInput
		if !decode(w, r, &p) {
			return
		}
		actor := identity(r)
		if !allowTarget(w, r, e, actor.AllowsRepo(p.Repo)) {
			return
		}
		// Unlike /scan, a preview can never fan out across repositories.
		if strings.TrimSpace(p.Repo) == "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			reply(w, 400, "error", "请在请求体中指定一个仓库")
			return
		}
		result, err := e.PreviewScanFor(r.Context(), actor, p.Repo, p.Source)
		scanResponse(w, r, e, p.Repo, result, err)
	}
}

// decode already checks the entire object for duplicates, malformed text
// and trailing data. Also reject case aliases and explicit null fields:
// in particular a null source must not silently mean all scanners.
type selectionInput pilot.ScanSelectionRequest

func (p *selectionInput) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for name, value := range fields {
		switch name {
		case "repo", "source", "preview_id", "indices", "idempotency_key":
			if string(value) == "null" {
				return pilot.ErrBulkFormat
			}
		default:
			return pilot.ErrBulkFormat
		}
	}
	return json.Unmarshal(raw, (*pilot.ScanSelectionRequest)(p))
}

func scanSelected(e *pilot.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			reply(w, 400, "error", "请仅在请求体中指定要创建的扫描任务")
			return
		}
		var p selectionInput
		if !decode(w, r, &p) {
			return
		}
		actor := identity(r)
		if !allowTarget(w, r, e, actor.AllowsRepo(p.Repo)) {
			return
		}
		result, err := e.SelectScan(r.Context(), actor, pilot.ScanSelectionRequest(p))
		scanResponse(w, r, e, p.Repo, result, err)
	}
}

func scanResponse(w http.ResponseWriter, r *http.Request, e *pilot.Engine, repo string, result any, err error) {
	// A storage fault also disables delegated authentication. Report the
	// fixed retry instruction without exposing a result or forcing a login.
	if errors.Is(err, pilot.ErrBulkUnavailable) {
		reply(w, 503, "error", pilot.ErrBulkUnavailable.Error())
		return
	}
	// A live scan may outlast a delegation or session. Do not return
	// private titles or receipt IDs to a revoked credential.
	actor := identity(r)
	if actor.Role != "admin" {
		current, ok := e.AuthenticateToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if !ok || current.ID != actor.ID || current.Role != actor.Role || !current.AllowsRepo(repo) {
			reply(w, 401, "error", "访问凭据已失效，请重新登录")
			return
		}
	}
	var limited *forge.RateLimitError
	switch {
	case err == nil:
		send(w, result)
	case r.URL.Path == "/api/scan/selected" && errors.Is(err, pilot.ErrScanBusy):
		// A concurrent request with this key may still commit. Keep its
		// original preview and retry the same key after a short delay.
		w.Header().Set("Retry-After", "2")
		reply(w, 429, "error", pilot.ErrScanBusy.Error())
	case errors.As(err, &limited):
		seconds := max(1, int(math.Ceil(time.Until(limited.RetryAt).Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		reply(w, 429, "error", limited.Error())
	case errors.Is(err, pilot.ErrBulkForbidden):
		reply(w, 403, "error", err.Error())
	case errors.Is(err, pilot.ErrBulkFormat):
		reply(w, 400, "error", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		reply(w, 409, "error", "扫描超时，请稍后重试")
	case errors.Is(err, context.Canceled):
		reply(w, 409, "error", "扫描已取消")
	default:
		reply(w, 409, "error", err.Error())
	}
}
