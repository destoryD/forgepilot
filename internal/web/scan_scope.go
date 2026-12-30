package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"forgepilot/internal/pilot"
)

type directScanInput struct {
	scanInput
	scope *pilot.ScanScope
}

// Retain the original decoder for old clients. An explicit expectation
// must never disappear through null, case folding or a missing list.
func (p *directScanInput) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	scope, guarded := fields["expected_scope"]
	if !guarded {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		return dec.Decode(&p.scanInput)
	}
	for k, v := range fields {
		if k != "repo" && k != "source" && k != "expected_scope" || string(v) == "null" {
			return pilot.ErrBulkFormat
		}
	}
	var lists map[string][]string
	if json.Unmarshal(scope, &lists) != nil || len(lists) != 2 {
		return pilot.ErrBulkFormat
	}
	for _, key := range []string{"repositories", "sources"} {
		if len(lists[key]) == 0 {
			return pilot.ErrBulkFormat
		}
		seen := map[string]bool{}
		for _, item := range lists[key] {
			if strings.TrimSpace(item) == "" || seen[item] {
				return pilot.ErrBulkFormat
			}
			seen[item] = true
		}
	}
	p.scope = &pilot.ScanScope{Repositories: lists["repositories"], Sources: lists["sources"]}
	return json.Unmarshal(raw, &p.scanInput)
}

func directScan(e *pilot.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p directScanInput
		if !decode(w, r, &p) {
			return
		}
		actor := identity(r)
		if !allowTarget(w, r, e, actor.AllowsRepo(p.Repo)) {
			return
		}
		var n int
		var err error
		if p.scope == nil {
			n, err = e.ScanRepository(r.Context(), p.Source, p.Repo)
		} else {
			n, err = e.ScanWithScope(r.Context(), actor, p.Source, p.Repo, *p.scope)
		}
		switch {
		case errors.Is(err, pilot.ErrBulkForbidden):
			reply(w, 403, "error", err.Error())
		case errors.Is(err, pilot.ErrBulkUnavailable):
			reply(w, 503, "error", err.Error())
		case errors.Is(err, pilot.ErrScanScopeChanged):
			// Preserve the standard error envelope. A scan can also return
			// 409 after partial work, so flag only this precondition failure.
			w.Header().Set("X-Scan-Scope", "changed")
			reply(w, http.StatusConflict, "error", err.Error())
		case err != nil:
			reply(w, 409, "error", err.Error())
		default:
			reply(w, 200, "message", fmt.Sprintf("扫描完成，新增 %d 个任务", n))
		}
	}
}
