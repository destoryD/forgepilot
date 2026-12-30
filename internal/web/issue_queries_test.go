package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIssueQueryHTTP(t *testing.T) {
	start := pullVolume(t, "live")
	e, h := start()
	tokens := []string{fixtureRoot}
	for _, role := range []string{"viewer", "approver", "operator"} {
		tokens = append(tokens, pullGrant(t, h, role))
	}
	get := func(token, path, prior string, status int) (string, string, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost/api/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("If-None-Match", prior)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		tag, state := w.Header().Get("ETag"), w.Header().Get("X-State-Tag")
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Request-ID") == "" {
			t.Fatalf("GET %s returned %d or missing headers", path, w.Code)
		}
		if status == 200 || status == 304 {
			if tag == "" || state == "" || (tag == prior) != (status == 304) || (w.Body.Len() == 0) != (status == 304) {
				t.Fatal("incorrect conditional response")
			}
		}
		return w.Body.String(), tag, state
	}
	before := accountHTTP(t, h, fixtureRoot, "access", "", 200)
	var prev, viewerTag string
	for _, token := range tokens {
		body, tag, state := get(token, "issues", prev, 200)
		// Explicit allowlist: full Task fields, body, journal and bindings must stay private.
		var result struct {
			Mode         string
			Total, Limit int
			Next         *string `json:"next_cursor"`
			Counts       map[string]int
			Issues       []struct {
				ID, Repo, Title, Source, Status, Group string
				Archived                               *bool
				Paused                                 bool
				Issue                                  int       `json:"issue_number"`
				Number                                 int       `json:"pr_number"`
				URL                                    string    `json:"pr_url"`
				Identity                               string    `json:"pr_identity"`
				Guard                                  string    `json:"issue_guard"`
				Updated                                time.Time `json:"updated_at"`
			}
		}
		d := json.NewDecoder(strings.NewReader(body))
		d.DisallowUnknownFields()
		want := map[string]int{"all": 1, "active": 0, "approval": 0, "linked": 1, "failed": 0, "cancelled": 0}
		if err := d.Decode(&result); err != nil || result.Mode != "live" || result.Total != 1 || result.Limit != 25 ||
			len(result.Issues) != 1 || !maps.Equal(result.Counts, want) || result.Next == nil || *result.Next != "" {
			t.Fatal("invalid response", err)
		}
		row := result.Issues[0]
		if row.ID != overlapID(1) || row.Title != "Repair Café" || row.Source != "issue" || row.Status != "pr_open" ||
			row.Group != "linked" || row.Issue != 701 || row.Number != 101 || row.Archived == nil || *row.Archived || row.Paused ||
			row.Guard != "" || row.Identity != "verified" || row.Updated.IsZero() || row.Repo != "demo/checkout" ||
			row.URL != "https://github.com/demo/checkout/pull/101" {
			t.Fatal("wrong local association")
		}
		if _, _, s := get(token, "v1/issues?archived=false&status=all", tag, 304); s != state {
			t.Fatal("alias state mismatch")
		}
		other := pullGET(t, h, token, "pulls", tag, 200)
		if other.state != state {
			t.Fatal("inconsistent generation")
		}
		prev = tag
		if token == tokens[1] {
			viewerTag = tag
		}
	}
	viewer := tokens[1]
	for _, suffix := range []string{"repo=demo%2Frestricted", "status=active", "archived=true", "q=not-for-projection", "q=issue"} {
		if body := accountHTTP(t, h, viewer, "v1/issues?"+suffix, "", 200); !strings.Contains(body, `"issues":[]`) || !strings.Contains(body, `"total":0`) {
			t.Fatal("expected empty issue list", suffix)
		}
	}
	for _, q := range []string{"CAFÉ", "#701", "#101", overlapID(1), "checkout"} {
		if body := accountHTTP(t, h, viewer, "issues?status=linked&limit=1&q="+url.QueryEscape(q), "", 200); !strings.Contains(body, overlapID(1)) {
			t.Fatal("missing query result", q)
		}
	}
	if before != accountHTTP(t, h, fixtureRoot, "access", "", 200) {
		t.Fatal("read mutated access or audit")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	_, h = start()
	_, tag, _ := get(viewer, "issues", viewerTag, 200)
	var me struct{ ID string }
	if json.Unmarshal([]byte(accountHTTP(t, h, viewer, "access/me", "", 200)), &me) != nil || me.ID == "" {
		t.Fatal("missing identity")
	}
	accountHTTP(t, h, fixtureRoot, "access/tokens/"+me.ID+"/revoke", "{}", 200)
	get(viewer, "v1/issues", tag, 401)
}

func TestIssueQueryHTTPValidation(t *testing.T) {
	_, h := pullVolume(t, "demo")()
	viewer := pullGrant(t, h, "viewer")
	for _, prefix := range []string{"issues", "v1/issues"} {
		if body := accountHTTP(t, h, viewer, prefix+"?limit=100", "", 200); !strings.Contains(body, `"mode":"demo"`) || !strings.Contains(body, `"issues":[]`) {
			t.Fatal("non-Issue demo tasks appeared")
		}
		accountHTTP(t, h, "", prefix, "", 401)
		accountHTTP(t, h, viewer, prefix, "{}", 403)
		for _, bad := range []string{"status=", "repo=", "archived=", "q=", "limit=", "cursor=", "status=pr_open", "status=tracking",
			"status=all&status=active", "repo=invalid", "limit=0", "limit=01", "limit=101", "limit=-1", "limit=1&limit=1",
			"archived=True", "q=%00", "q=%FF", "q=%1F", "cursor=bad", "sort=created_at", "source=issue", "paused=true",
			"q=" + url.QueryEscape(strings.Repeat("测", 161)), "q=" + strings.Repeat("a", 4097)} {
			accountHTTP(t, h, viewer, prefix+"?"+bad, "", 400)
		}
	}
}
