package web

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestTokenTodayHTTP(t *testing.T) {
	const path, repo = "state?view=token_today", "demo/checkout"
	// The fixture includes 99 days of older buckets, two repositories
	// today, and one independent planning bucket visible only to admins.
	state := map[string]any{}
	e := reportEncodingEngine(t, repo, "demo/private", state)
	get := goalReader(t, Handler(e, fixtureRoot))
	mint := func(name string, repos ...string) string {
		t.Helper()
		token, _, err := e.MintForRepos(name, "viewer", 1, repos)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	viewer, empty := mint("global"), mint("empty", "demo/empty")
	reader, grant, err := e.MintForRepos("reader", "viewer", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	check := func(token, prior string, buckets float64, planning bool) string {
		t.Helper()
		want := map[string]any{
			"view": "token_today", "mode": "live", "day": state["day"], "planning": planning, "partial": false,
			"calls": 4 * buckets, "missing": buckets, "estimated": buckets, "archived": 4 * buckets,
			"input": 30 * buckets, "output": 12 * buckets,
		}
		w := get(token, path, prior, 200)
		var got map[string]any
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || !maps.Equal(got, want) {
			t.Fatalf("unexpected today payload %s, want %v", w.Body, want)
		}
		tag := w.Header().Get("ETag")
		pulse := get(token, "state?view=summary", tag, 200).Header().Get("X-State-Tag")
		if !strings.HasPrefix(tag, `"token_today.`) || pulse == "" || w.Header().Get("X-State-Tag") != pulse ||
			get(token, "v1/"+path, tag, 304).Header().Get("X-State-Tag") != pulse {
			t.Fatal("today validator or authorized state tag mismatch")
		}
		return tag
	}
	history := get(fixtureRoot, "tokens/history", "", 200).Header().Get("ETag")
	admin := check(fixtureRoot, history, 3, true)
	global := check(viewer, admin, 2, false)
	scoped := check(reader, global, 1, false)
	check(empty, scoped, 0, false)
	for _, extra := range []string{"&goal=0123456789abcdef", "&view=token_today", "&repo=" + repo, "&"} {
		get(reader, path+extra, scoped, 400)
	}
	get("", path, admin, 401)
	if err := e.RevokeToken(grant.ID); err != nil {
		t.Fatal(err)
	}
	get(reader, path, scoped, 401)
}
