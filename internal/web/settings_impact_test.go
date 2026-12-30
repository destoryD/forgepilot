package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

// Reuse the frozen, digest-checked patch from TestReviewRetryHTTP. Its source
// attempt already incurred a cost. Only HTTP may authorize another attempt.
func TestSettingsImpactHTTP(t *testing.T) {
	const saved = `{
		"mode":"live","paused":true,"schema_version":9,
		"tasks":[{
			"id":"abc123deafbeef90","repo":"demo/checkout","base":"main","branch":"forgepilot/abc123deafbeef90",
			"key":"3ebd1172ecf696d414033dfd88445c279a46e8ae6fcc627866c8a2e1db346152",
			"source":"manual","title":"Fix cart","status":"failed","attempt":1,"max_attempts":2,
			"summary":"Repair checkout","diff":"-before\n+after\n","files":["src/a.txt"],
			"cost_usd":0.125,"agent_calls":[{"attempt":1,"stage":"code","name":"writer","status":"ok",
				"time":"2026-01-01T12:00:00Z","provider":"default","model":"mock","duration_ms":100,"cost_usd":0.125}],
			"path_info":{"scope":"e1da15c8db9f70869515083245c923560f11944686d5cfc4c277b53dd2787f30"}
		}],
		"review_candidates":{"abc123deafbeef90":{
			"source_attempt":1,"base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"changes":{"src/a.txt":"retained-body-marker\nafter\n"},
			"digest":"79d5b7c6bde88bf13cc088e4e4f87183c099c4809ba4090414e89fe325a0339b"
		}}
	}`
	const id = "abc123deafbeef90"
	const detail = "tasks/" + id
	e, file := webhookServerSnapshot(t, []byte(saved))
	h := Handler(e, fixtureRoot)
	cfg := e.Settings(true).Defaults
	read := func() []byte {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	state := func() pilot.State {
		t.Helper()
		var s pilot.State
		if json.Unmarshal(read(), &s) != nil || len(s.Tasks) != 1 || s.Tasks[0].ID != id || !s.Paused {
			t.Fatal("invalid review volume")
		}
		return s
	}
	post := func(token, path, body string, status int) string {
		t.Helper()
		// This helper checks API version, no-store and the standard error
		// envelope (including the response's exact correlation ID).
		raw := postScanPreview(t, h, token, path, body, status).Body.String()
		for _, private := range []string{id, "demo/checkout", "retained-body-marker", "src/a.txt",
			"Fix cart", "authorized_revision", "review_candidates", "79d5b7c6bde88bf1", "private-input", fixtureRoot} {
			if strings.Contains(raw, private) {
				t.Fatalf("private data in %s response", path)
			}
		}
		return raw
	}
	valid := regexp.MustCompile(`^[a-f0-9]{64}$`)
	preview := func(body, revision string, count int) string {
		t.Helper()
		before := read()
		var guard string
		for _, path := range []string{"settings/impact", "v1/settings/impact"} {
			raw := post(fixtureRoot, path, body, 200)
			guard = ""
			var out map[string]json.RawMessage
			if json.Unmarshal([]byte(raw), &out) != nil || len(out) != 3 ||
				string(out["revision"]) != strconv.Quote(revision) || string(out["queued_reviews"]) != strconv.Itoa(count) ||
				json.Unmarshal(out["review_guard"], &guard) != nil || !valid.MatchString(guard) {
				t.Fatalf("expected a guarded impact of %d on %s", count, path)
			}
		}
		if !bytes.Equal(before, read()) || e.Settings(true).Revision != revision {
			t.Fatal("impact preview changed the volume or settings")
		}
		return guard
	}
	quote := func(queued bool) string {
		t.Helper()
		var row struct {
			Status string
			Quote  pilot.ReviewRetryQuote `json:"review_retry"`
		}
		raw := accountHTTP(t, h, fixtureRoot, detail, "", 200)
		q := &row.Quote
		if json.Unmarshal([]byte(raw), &row) != nil || q.Queued != queued || q.SourceAttempt != 1 || q.EstimateUSD <= 0 ||
			q.BaseSHA != strings.Repeat("b", 40) || queued && (row.Status != "queued" || q.Revision != "") ||
			!queued && (row.Status != "failed" || !valid.MatchString(q.Revision)) {
			t.Fatal("wrong public review state")
		}
		return q.Revision
	}
	draft := func(rev, fields string) string { return fmt.Sprintf(`{"revision":%q,%s}`, rev, fields) }
	confirm := func(body, guard string) string {
		return strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"review_guard":%q}`, guard)
	}
	initial := e.Settings(true).Revision
	first := draft(initial, `"values":{"workers":3}`)
	for _, role := range []string{"", "operator", "viewer", "approver"} {
		var token string
		code := 401
		if role != "" {
			var err error
			token, _, err = e.MintToken("impact-"+role, role, 1)
			if err != nil {
				t.Fatal(err)
			}
			code = 403
		}
		for _, prefix := range []string{"", "v1/"} {
			post(token, prefix+"settings/impact", first, code)
			post(token, prefix+"settings", first, code)
		}
	}
	before := read()
	for _, invalid := range []string{
		`null`, draft(initial, `"Revision":"private-input","reset":true`),
		draft(initial, `"values":{"workers":2,"workers":3}`), draft(initial, `"reset":true,"queued_reviews":0`),
		confirm(first, strings.Repeat("a", 64)),
	} {
		post(fixtureRoot, "settings/impact", invalid, 400)
	}
	for _, fields := range []string{`"values":{"unknown":"private-input"}`, `"values":{"workers":0}`,
		`"values":{"model_endpoint":"private-input"}`, `"values":{"workers":3},"reset":true`, `"rollback":"private-input"`} {
		post(fixtureRoot, "v1/settings/impact", draft(initial, fields), 409)
	}
	if !bytes.Equal(read(), before) {
		t.Fatal("invalid previews wrote to the volume")
	}
	preview(first, initial, 0)
	post(fixtureRoot, "v1/settings", first, 200) // no queued work yet
	version := e.Settings(true).Revision
	if version == initial {
		t.Fatal("initial update did not apply")
	}
	for _, step := range []struct {
		fields  string
		workers int
	}{
		{`"values":{"workers":4}`, 4},
		{`"reset":true`, cfg.Workers},
		{fmt.Sprintf(`"rollback":%q`, version), 3},
	} {
		current := e.Settings(true)
		body := draft(current.Revision, step.fields)
		empty := preview(body, current.Revision, 0)
		authorization := quote(false)
		accountHTTP(t, h, fixtureRoot, detail+"/review-retry", fmt.Sprintf(`{"revision":%q,"confirmed":true}`, authorization), 200)
		quote(true)
		queued := state()
		candidate := queued.ReviewCandidates[id]
		if candidate.AuthorizedRevision != current.Revision || queued.Tasks[0].ReviewSource != 1 {
			t.Fatal("one-shot authorization was not persisted")
		}
		// Saving attempts are audited. Compare all business data independently.
		untouched := scanPreviewState(t, cfg)
		guard := preview(body, current.Revision, 1)
		noChange := draft(current.Revision, fmt.Sprintf(`"values":{"workers":%d}`, current.Config.Workers))
		preview(noChange, current.Revision, 0)
		post(fixtureRoot, "settings", noChange, 200)
		post(fixtureRoot, "settings", body, 409)
		post(fixtureRoot, "v1/settings", confirm(body, empty), 409)
		post(fixtureRoot, "settings", confirm(draft(current.Revision, `"values":{"workers":5}`), guard), 409)
		if current.Revision == version {
			// The guard counts towards the normal request size limit. A valid
			// preview alone must never consume the grant or bypass that limit.
			large := strings.Repeat(" ", (512<<10)-len(body)) + body
			if preview(large, current.Revision, 1) != guard {
				t.Fatal("irrelevant whitespace changed the settings guard")
			}
			post(fixtureRoot, "v1/settings/impact", " "+large, 413)
			post(fixtureRoot, "settings", confirm(large, guard), 413)
			// Reset and rollback can even point at the same effective defaults.
			reset := draft(current.Revision, `"reset":true`)
			rollback := draft(current.Revision, fmt.Sprintf(`"rollback":%q`, initial))
			post(fixtureRoot, "settings", confirm(rollback, preview(reset, current.Revision, 1)), 409)
			post(fixtureRoot, "settings", confirm(confirm(body, guard), guard), 400)
			post(fixtureRoot, "v1/settings", draft(current.Revision, `"reset":true,"review_guard":{}`), 400)
		}
		if !reflect.DeepEqual(untouched, scanPreviewState(t, cfg)) || e.Settings(true).Revision != current.Revision {
			t.Fatal("an unconfirmed change or no-op mutated review evidence, charges or settings")
		}
		quote(true)
		save := confirm(body, guard)
		var accepted struct{ Message string }
		raw := post(fixtureRoot, "settings", save, 200)
		if json.Unmarshal([]byte(raw), &accepted) != nil || !strings.Contains(accepted.Message, "1") || !strings.Contains(accepted.Message, "重审") {
			t.Fatal("save did not report the revoked review count")
		}
		next := e.Settings(true)
		if next.Revision == current.Revision || next.Config.Workers != step.workers || quote(false) == authorization {
			t.Fatal("confirmed settings did not revoke the original authorization")
		}
		after := state()
		job := after.Tasks[0]
		candidate.AuthorizedRevision = ""
		if !reflect.DeepEqual(after.ReviewCandidates[id], candidate) || job.Status != "failed" || job.ReviewSource != 0 ||
			job.Attempt != 1 || job.Error == "" || job.Diff != queued.Tasks[0].Diff || job.Cost != .125 ||
			len(job.Calls) != 1 || !reflect.DeepEqual(job.Calls, queued.Tasks[0].Calls) || after.Spent != queued.Spent ||
			!reflect.DeepEqual(after.RepoSpend, queued.RepoSpend) || !reflect.DeepEqual(after.RoleSpend, queued.RoleSpend) ||
			!reflect.DeepEqual(after.History, queued.History) || len(after.Pending) != 0 || len(after.Inflight) != 0 {
			t.Fatal("revocation lost the patch, altered the bill or started another attempt")
		}
		untouched = scanPreviewState(t, cfg)
		post(fixtureRoot, "v1/settings/impact", body, 409)
		post(fixtureRoot, "v1/settings", save, 409)
		if !reflect.DeepEqual(untouched, scanPreviewState(t, cfg)) {
			t.Fatal("stale confirmation changed the volume")
		}
	}
}
