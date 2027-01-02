package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestRoleScopeConfirmationHTTP(t *testing.T) {
	e, _ := webhookServerSnapshot(t, []byte(`{"mode":"live","paused":true,"schema_version":10,"tasks":[]}`))
	h := Handler(e, fixtureRoot)
	post := func(path, body string, status int) string {
		t.Helper()
		return postScanPreview(t, h, fixtureRoot, path, body, status).Body.String()
	}
	revision := func() string { return e.Settings(true).Revision }
	body := func(values string) string { return fmt.Sprintf(`{"revision":%q,"values":%s}`, revision(), values) }
	const restricted = `{"agents":{"specialists":[{"stage":"review","name":"QA","enabled":true,"repositories":["demo/checkout"]}]}}`
	post("settings", body(restricted), 200)
	post("settings", body(`{"workers":3}`), 200)
	// An old client can obtain the new revision and edit an unrelated
	// profile while silently omitting the role's unfamiliar restriction.
	rev := revision()
	draft := body(`{"agents":{"main":{"model":"alternate"},"specialists":[{"stage":"review","name":"QA","enabled":true}]}}`)
	impact := func(req string) pilot.SettingsImpact {
		t.Helper()
		var p pilot.SettingsImpact
		raw := post("v1/settings/impact", req, 200)
		if json.Unmarshal([]byte(raw), &p) != nil || p.RoleScopeChanges != 1 || p.QueuedReviews != 0 || p.ReviewGuard == "" || p.Revision != rev || strings.Contains(raw, "demo/checkout") {
			t.Fatal("missing or unsafe impact", raw)
		}
		return p
	}
	quote := impact(draft)
	extra := func(s string) string { return strings.TrimSuffix(draft, "}") + "," + s + "}" }
	guard := fmt.Sprintf(`"review_guard":%q`, quote.ReviewGuard)
	confirm := `"confirm_role_scopes":true`
	for _, prefix := range []string{"", "v1/"} {
		post(prefix+"settings/impact", extra(confirm), 400)
		for _, request := range []string{draft, extra(guard), extra(confirm), extra(guard + `,"confirm_role_scopes":false`), strings.Replace(extra(guard+","+confirm), "alternate", "different", 1)} {
			post(prefix+"settings", request, 409)
			if revision() != rev || e.Settings(true).Config.Team.Specialists[0].Repositories == nil {
				t.Fatal("lost scope after rejected write")
			}
		}
	}
	reset := fmt.Sprintf(`{"reset":true,"revision":%q}`, rev)
	impact(reset)
	post("settings", reset, 409)
	post("settings", extra(guard+","+confirm), 200)
	if revision() == rev || e.Settings(true).Config.Team.Specialists[0].Repositories != nil {
		t.Fatal("confirmed change did not apply")
	}
	post("v1/settings", extra(guard+","+confirm), 409)
}
