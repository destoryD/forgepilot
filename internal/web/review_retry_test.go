package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestReviewRetryHTTP(t *testing.T) {
	// Frozen schema 9 fixture. The marker is an unchanged source line, absent
	// from the public diff. Opening the volume verifies both stored digests.
	const saved = `{
		"mode":"live","paused":true,"schema_version":9,
		"tasks":[{
			"id":"abc123deafbeef90","repo":"demo/checkout","base":"main","branch":"forgepilot/abc123deafbeef90",
			"key":"3ebd1172ecf696d414033dfd88445c279a46e8ae6fcc627866c8a2e1db346152",
			"source":"manual","title":"Fix cart","status":"failed","attempt":1,"max_attempts":2,
			"summary":"Repair checkout","diff":"-before\n+after\n","files":["src/a.txt"],
			"path_info":{"scope":"e1da15c8db9f70869515083245c923560f11944686d5cfc4c277b53dd2787f30"}
		}],
		"review_candidates":{"abc123deafbeef90":{
			"source_attempt":1,"base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"changes":{"src/a.txt":"retained-body-marker\nafter\n"},
			"digest":"79d5b7c6bde88bf13cc088e4e4f87183c099c4809ba4090414e89fe325a0339b"
		}}
	}`
	const detail = "tasks/abc123deafbeef90"
	const retry = detail + "/review-retry"
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "mock", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}})
	}
	if err := os.WriteFile(filepath.Join(cfg.Data, "live.json"), []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *pilot.Engine {
		t.Helper()
		clients := webhookClients{}
		e, err := pilot.Open(cfg, clients, clients, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("HTTP approval ran tests on the request thread")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
	h := Handler(e, fixtureRoot)
	grant := func(role, repo string) string {
		t.Helper()
		token, _, err := e.MintForRepos(role, role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	op := grant("operator", "demo/checkout")
	actor, ok := e.AuthenticateToken(op)
	if !ok {
		t.Fatal("operator grant")
	}
	other := grant("operator", "demo/other")
	viewer, approver := grant("viewer", "demo/checkout"), grant("approver", "demo/checkout")
	checkPublic := func(raw string) {
		t.Helper()
		for _, key := range []string{"review_candidates", "retained-body-marker", "authorized_revision", "79d5b7c6bde88bf13cc088e4e4f87183c099c4809ba4090414e89fe325a0339b"} {
			if strings.Contains(raw, key) {
				t.Fatal("private review data exposed", key)
			}
		}
	}
	call := func(key, path, body string, code int) string {
		t.Helper()
		raw := accountHTTP(t, h, key, path, body, code)
		checkPublic(raw)
		return raw
	}
	quote := func(key, prior string, code int) (pilot.ReviewRetryQuote, string) {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost/api/v1/"+detail, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		tag := w.Header().Get("ETag")
		if w.Code != code || tag == "" || (tag == prior) != (code == 304) ||
			w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-State-Tag") == "" {
			t.Fatal("invalid conditional response", w.Code, tag)
		}
		var d struct {
			Quote pilot.ReviewRetryQuote `json:"review_retry"`
		}
		if code == 304 {
			if w.Body.Len() != 0 {
				t.Fatal("conditional hit returned content")
			}
		} else {
			checkPublic(w.Body.String())
			if json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Quote.SourceAttempt != 1 || d.Quote.BaseSHA != strings.Repeat("b", 40) || d.Quote.EstimateUSD <= 0 {
				t.Fatal("missing or invalid quote")
			}
		}
		return d.Quote, tag
	}
	confirm := func(q pilot.ReviewRetryQuote) string {
		return fmt.Sprintf(`{"revision":%q,"confirmed":true}`, q.Revision)
	}
	first, tag := quote(op, "", 200)
	if first.Queued || len(first.Revision) != 64 {
		t.Fatal("missing actionable revision")
	}
	quote(op, tag, 304)
	admin, _ := quote(fixtureRoot, tag, 200)
	if len(admin.Revision) != 64 || admin.Revision == first.Revision {
		t.Fatal("shared approval across actors")
	}
	call("", retry, confirm(first), 401)
	call(other, detail, "", 404)
	for _, key := range []string{viewer, approver, other} {
		for _, prefix := range []string{"", "v1/"} {
			call(key, prefix+retry, confirm(first), 403)
		}
	}
	checkRead := func() {
		t.Helper()
		for _, key := range []string{viewer, approver} {
			if strings.Contains(call(key, detail, "", 200), `"review_retry"`) {
				t.Fatal("read-only detail exposed quote")
			}
		}
		for _, path := range []string{"state", "state?view=summary", "state?view=report", "tasks"} {
			if strings.Contains(call(fixtureRoot, path, "", 200), `"review_retry"`) {
				t.Fatal("quote outside task detail", path)
			}
		}
	}
	checkRead()
	call(op, retry, confirm(admin), 409)
	call(fixtureRoot, retry, confirm(first), 409)
	for _, body := range []string{`{"confirmed":"true"}`, `{"confirmed":true,"confirmed":true}`, `{"revision":"r","changes":{}}`, `{"Revision":"r","revision":"r"}`} {
		call(op, retry, body, 400)
	}
	call(op, retry, `{}`, 409)
	call(op, retry, `{"Revision":"r"}`, 409)
	call(op, retry, `{"confirmed":true,"revision":"bad"}`, 409)
	call(op, retry, strings.Replace(confirm(first), "true", "false", 1), 409)
	quote(op, tag, 304)

	// Price changes invalidate the quote even though the failed task is unchanged.
	call(fixtureRoot, "settings", fmt.Sprintf(`{"revision":%q,"values":{"input_per_million_usd":2}}`, e.Settings(true).Revision), 200)
	next, freshTag := quote(op, tag, 200)
	if next.Revision == first.Revision || next.EstimateUSD <= first.EstimateUSD {
		t.Fatal("stale cost")
	}
	call(op, retry, confirm(first), 409)
	call(fixtureRoot, retry, confirm(admin), 409)
	call(op, "v1/"+retry, confirm(next), 200)
	call(op, retry, confirm(next), 409)
	queued, queuedTag := quote(op, freshTag, 200)
	if !queued.Queued || queued.Revision != "" || queued.EstimateUSD != next.EstimateUSD {
		t.Fatal("queued quote is stale or reusable")
	}
	quote(op, queuedTag, 304)
	checkRead()

	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	h = Handler(e, fixtureRoot)
	restored, _ := quote(op, "", 200)
	if restored != queued {
		t.Fatal("lost queued authorization")
	}
	call(op, retry, confirm(next), 409)
	_, audit := e.AccessList()
	count := 0
	for _, row := range audit {
		if row.Action == "tasks.review-retry" {
			count++
			if row.Actor != actor.ID || row.Role != "operator" || row.Target != "1b1919ce9171e80328f49d9d" {
				t.Fatal("incorrect audit attribution")
			}
		}
	}
	if count != 1 {
		t.Fatal("unexpected number of accepted review retries", count)
	}
}
