package web

import (
	"context"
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
		if strings.TrimSpace(p.Repo) == "" || r.URL.RawQuery != "" {
			reply(w, 400, "error", "请在请求体中指定一个仓库")
			return
		}
		result, err := e.PreviewScan(r.Context(), p.Repo, p.Source)
		// A live scan may outlast a delegation or session. Do not return
		// private titles if the original credential is no longer valid.
		if actor.Role != "admin" {
			current, ok := e.AuthenticateToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if !ok || current.ID != actor.ID || current.Role != actor.Role || !current.AllowsRepo(p.Repo) {
				reply(w, 401, "error", "访问凭据已失效，请重新登录")
				return
			}
		}
		var limited *forge.RateLimitError
		switch {
		case errors.As(err, &limited):
			seconds := max(1, int(math.Ceil(time.Until(limited.RetryAt).Seconds())))
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			reply(w, 429, "error", limited.Error())
		case errors.Is(err, context.DeadlineExceeded):
			reply(w, 409, "error", "扫描预览超时，请稍后重试")
		case errors.Is(err, context.Canceled):
			reply(w, 409, "error", "扫描预览已取消")
		case err != nil:
			// PreviewScan replaces remote errors with safe local messages.
			reply(w, 409, "error", err.Error())
		default:
			send(w, result)
		}
	}
}
