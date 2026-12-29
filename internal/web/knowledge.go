package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"forgepilot/internal/pilot"
)

func knowledgeRoutes(mux *http.ServeMux, e *pilot.Engine) {
	mux.HandleFunc("GET /api/knowledge", func(w http.ResponseWriter, r *http.Request) {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || query.Get("repo") == "" {
			reply(w, 400, "error", "请提供有效仓库")
			return
		}
		for key, values := range query {
			if len(values) != 1 || key != "repo" && key != "q" && key != "kind" && key != "page" {
				reply(w, 400, "error", "存在重复或无效查询参数")
				return
			}
		}
		page := 1
		if query.Has("page") {
			page, err = strconv.Atoi(query.Get("page"))
			if err != nil || page < 1 {
				reply(w, 400, "error", "页码须为正整数")
				return
			}
		}
		if !allowTarget(w, r, e, identity(r).AllowsRepo(query.Get("repo"))) {
			return
		}
		result, err := e.SearchKnowledge(query.Get("repo"), query.Get("q"), query.Get("kind"), page)
		if err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(result)
	})
	mux.HandleFunc("POST /api/knowledge", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Repo string `json:"repo"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Repo == "" || r.URL.RawQuery != "" {
			reply(w, 400, "error", "请在请求体中指定一个仓库")
			return
		}
		if err := e.Reindex(r.Context(), body.Repo); err != nil {
			reply(w, 409, "error", err.Error())
			return
		}
		reply(w, 200, "message", "已更新仓库索引")
	})
}
