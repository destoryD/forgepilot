package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

// Decode with an allowlist to catch accidental embedding of task details,
// journals, costs, workflow settings or numeric GitHub database identities.
type pullHTTPPage struct {
	Mode         string
	Total, Limit int
	Next         string `json:"next_cursor"`
	Counts       map[string]int
	Pulls        []struct {
		ID, Repo, Title, Source, Status, Group string
		Archived                               bool
		Number                                 int       `json:"pr_number"`
		Issue                                  int       `json:"issue_number"`
		URL                                    string    `json:"pr_url"`
		Identity                               string    `json:"pr_identity"`
		Updated                                time.Time `json:"updated_at"`
	}
	tag, state string
}

func pullGET(t *testing.T, h http.Handler, token, path, prior string, want int) pullHTTPPage {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/"+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if prior != "" {
		req.Header.Set("If-None-Match", prior)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Request-ID") == "" {
		t.Fatalf("GET %.100s: status %d, expected %d or missing headers", path, w.Code, want)
	}
	for _, marker := range []string{"not-for-projection", "private-scope", "sensitive-title", "model-key-fixture", "900719925474099", "untrusted.invalid", "private-branch", "confidential-label"} {
		if strings.Contains(w.Body.String(), marker) {
			t.Fatalf("GET leaked %s", marker)
		}
	}
	p := pullHTTPPage{tag: w.Header().Get("ETag"), state: w.Header().Get("X-State-Tag")}
	if want != 200 && want != 304 {
		return p
	}
	if p.tag == "" || p.state == "" || (p.tag == prior) != (want == 304) {
		t.Fatal("unexpected pull validators")
	}
	if want == 304 {
		if w.Body.Len() != 0 {
			t.Fatal("cached pull query returned a body")
		}
		return p
	}
	if !strings.Contains(w.Body.String(), `"next_cursor":`) {
		t.Fatal("missing next_cursor")
	}
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Pulls == nil || len(p.Pulls) > p.Limit || p.Total < len(p.Pulls) {
		t.Fatal("invalid pull page")
	}
	for i, row := range p.Pulls {
		if row.ID == "" || row.Repo == "" || row.Status == "" || row.Source == "" || row.Updated.IsZero() ||
			i > 0 && row.Updated.After(p.Pulls[i-1].Updated) {
			t.Fatal("invalid pull row or sort order")
		}
		if row.URL != "" && row.URL != fmt.Sprintf("https://github.com/%s/pull/%d", row.Repo, row.Number) {
			t.Fatal("unsafe or unrelated GitHub link")
		}
	}
	return p
}

func (p pullHTTPPage) check(t *testing.T, total int, counts map[string]int, ids ...int) {
	t.Helper()
	if p.Total != total || !maps.Equal(p.Counts, counts) || len(p.Pulls) != len(ids) {
		t.Fatalf("unexpected page: total %d, counts %v, rows %d, want %d, %v, %d", p.Total, p.Counts, len(p.Pulls), total, counts, len(ids))
	}
	for i, id := range ids {
		if p.Pulls[i].ID != overlapID(id) {
			t.Fatalf("unexpected task at position %d, want %d", i, id)
		}
	}
}

func pullCounts(tracking, attention, merged, closed int) map[string]int {
	return map[string]int{"all": tracking + attention + merged + closed, "tracking": tracking, "attention": attention, "merged": merged, "closed": closed}
}

// Never start workers. The nil Forge interface and rejecting model transport
// ensure these local reads cannot fetch GitHub or call a model.
func pullVolume(t *testing.T, mode string) func() (*pilot.Engine, http.Handler) {
	t.Helper()
	cfg := pilot.Defaults()
	cfg.Data, cfg.Mode = t.TempDir(), mode
	cfg.Endpoint, cfg.Model, cfg.InputPrice, cfg.OutputPrice = "https://model.invalid/v1", "offline", 1, 1
	for _, name := range []string{"demo/checkout", "demo/restricted"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}})
	}
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := pilot.State{Mode: mode, Schema: 10, Paused: true}
	if mode == "live" {
		s.Bindings = map[string]pilot.PullIdentity{}
		s.Pending = map[string]forge.Publication{}
	}
	add := func(n int, status string, number int) *pilot.Task {
		id := overlapID(n)
		task := &pilot.Task{ID: id, Key: "not-for-projection" + id, Title: fmt.Sprintf("Work %d", n), Description: "not-for-projection",
			Status: status, Repo: "demo/checkout", Base: "main", Branch: "private-branch/" + id, Max: 3, Attempt: 1,
			// Deliberately reverse creation and update order.
			Created: stamp.Add(-time.Duration(n) * time.Hour), Updated: stamp.Add(time.Duration(n) * time.Minute),
			Source: "manual", Files: []string{"src/item.go"},
			Diff: "not-for-projection", Summary: "not-for-projection", Labels: []string{"confidential-label"}}
		if n == 10 {
			task.Repo = "demo/restricted"
		}
		if number > 0 {
			task.Number, task.Head = number, strings.Repeat("a", 40)
			task.PR = fmt.Sprintf("https://github.com/%s/pull/%d", task.Repo, number)
			task.PathInfo.Published = []string{"src/item.go"}
			if n != 2 {
				s.Bindings[id] = pilot.PullIdentity{RepoID: 9007199254740993, PRID: 9007199254740995 + int64(number)}
			}
		}
		s.Tasks = append(s.Tasks, task)
		return task
	}
	if mode == "demo" {
		add(1, "pr_open", 0)
		add(2, "failed", 0)
	} else {
		first := add(1, "pr_open", 101)
		first.Source, first.IssueNumber, first.Title = "issue", 701, "Repair Café"
		legacy := add(2, "pr_open", 102)
		legacy.Title, legacy.PR = "token=sensitive-title", "https://untrusted.invalid/demo/checkout/pull/102"
		merged := add(3, "merged", 103)
		merged.Archived, merged.PR = true, "https://github.com/demo/restricted/pull/103"
		add(4, "closed", 104).PR = "https://github.com/demo/checkout/pull/999"
		// Two tasks may reference one PR. Do not collapse a failed repair.
		failed := add(5, "failed", 101)
		failed.Source, failed.PR = "ci", first.PR+"?private=not-for-projection"
		add(6, "queued", 106)
		add(7, "cancelled", 107).Title = "prefix-model-key-fixture-suffix"
		task := add(8, "awaiting_approval", 108)
		pin := s.Bindings[task.ID]
		pub := forge.Publication{Repo: task.Repo, Base: task.Base, Branch: task.Branch, BaseSHA: strings.Repeat("b", 40), Title: task.Title,
			Body: "not-for-projection", PreparedAt: stamp, ExpectedHead: task.Head, ExpectedPR: task.Number, ExpectedRepoID: pin.RepoID, ExpectedPRID: pin.PRID,
			Original: map[string]string{"src/item.go": "old"}, Changes: map[string]string{"src/item.go": "not-for-projection"}}
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		task.JournalDigest, task.ApprovalID = fmt.Sprintf("%x", sha256.Sum256(raw)), strings.Repeat("c", 64)
		s.Pending[task.ID] = pub
		hidden := add(9, "pr_open", 109)
		hidden.Title, hidden.PathInfo.Published = "private-scope", []string{"private-scope/file.go"}
		add(10, "merged", 110).Title = "Restricted project"
		add(11, "failed", 0)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg.Data, mode+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return func() (*pilot.Engine, http.Handler) {
		t.Helper()
		models := &agent.Client{APIKey: "model-key-fixture", HTTPClient: &http.Client{Transport: goalPlanTransport(func(*http.Request) (*http.Response, error) {
			t.Error("unexpected model request")
			return nil, fmt.Errorf("offline")
		})}}
		e, err := pilot.Open(cfg, webhookClients{}, models, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Fatal("unexpected test execution")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e, Handler(e, fixtureRoot)
	}
}

func pullGrant(t *testing.T, h http.Handler, role string) string {
	t.Helper()
	raw := accountHTTP(t, h, fixtureRoot, "access/tokens", `{"name":"pull-list","days":1,"role":"`+role+`","repositories":["demo/checkout"]}`, 200)
	var auth struct{ Token string }
	if json.Unmarshal([]byte(raw), &auth) != nil || auth.Token == "" {
		t.Fatal("could not create scoped reader")
	}
	return auth.Token
}

func TestPullQueryHTTP(t *testing.T) {
	start := pullVolume(t, "live")
	e, h := start()
	tokens := []string{}
	for _, role := range []string{"viewer", "approver", "operator"} {
		tokens = append(tokens, pullGrant(t, h, role))
	}
	viewer := tokens[0]
	before := accountHTTP(t, h, fixtureRoot, "access", "", 200)
	all := pullGET(t, h, fixtureRoot, "pulls", "", 200)
	if all.Mode != "live" || all.Limit != 25 || all.Next != "" {
		t.Fatal("bad defaults")
	}
	all.check(t, 9, pullCounts(1, 5, 2, 1), 10, 8, 7, 6, 5, 4, 3, 2, 1)
	counts := pullCounts(1, 5, 1, 1)
	expected := []struct {
		status, group string
		number        int
		link          bool
	}{
		{"awaiting_approval", "attention", 108, true},
		{"cancelled", "attention", 107, true},
		{"queued", "attention", 106, true},
		{"failed", "attention", 101, false},
		{"closed", "closed", 104, false},
		{"merged", "merged", 103, false},
		{"pr_open", "attention", 102, false},
		{"pr_open", "tracking", 101, true},
	}
	for _, token := range tokens {
		p := pullGET(t, h, token, "v1/pulls", all.tag, 200)
		p.check(t, 8, counts, 8, 7, 6, 5, 4, 3, 2, 1)
		if cached := pullGET(t, h, token, "pulls", p.tag, 304); cached.state != p.state || cached.state == all.state {
			t.Fatal("scope or cache validator mismatch")
		}
		for i, row := range p.Pulls {
			want := expected[i]
			identity := "verified"
			if row.Number == 102 {
				identity = "legacy"
			}
			if row.Repo != "demo/checkout" || row.Group != want.group || row.Status != want.status || row.Identity != identity || row.Number != want.number {
				t.Fatalf("incorrect local classification for row %d", i)
			}
			if (row.URL != "") != want.link {
				t.Fatal("missing valid or exposed unsafe pull link", i)
			}
		}
		first := p.Pulls[7]
		if first.Number != 101 || first.Issue != 701 || first.Source != "issue" || first.Title != "Repair Café" || !p.Pulls[5].Archived {
			t.Fatal("missing task metadata")
		}
		pullGET(t, h, token, "pulls?repo=demo%2Frestricted", "", 200).check(t, 0, pullCounts(0, 0, 0, 0))
	}
	for _, q := range []string{"private-scope", overlapID(9), "#109", "restricted", overlapID(10), "#110", "not-for-projection", "confidential-label", "sensitive-title", "model-key-fixture"} {
		pullGET(t, h, viewer, "pulls?q="+url.QueryEscape(q), "", 200).check(t, 0, pullCounts(0, 0, 0, 0))
	}
	pullGET(t, h, fixtureRoot, "pulls?q=%23109", "", 200).check(t, 0, pullCounts(0, 0, 0, 0))
	pullGET(t, h, viewer, "pulls?status=attention", "", 200).check(t, 5, counts, 8, 7, 6, 5, 2)
	pullGET(t, h, viewer, "pulls?status=tracking", "", 200).check(t, 1, counts, 1)
	pullGET(t, h, viewer, "pulls?status=merged&archived=false", "", 200).check(t, 0, pullCounts(1, 5, 0, 1))
	pullGET(t, h, viewer, "pulls?status=closed", "", 200).check(t, 1, counts, 4)
	pullGET(t, h, viewer, "pulls?archived=true", "", 200).check(t, 1, pullCounts(0, 0, 1, 0), 3)
	pullGET(t, h, fixtureRoot, "pulls?repo=demo%2Fcheckout&archived=all&status=all", "", 200).check(t, 8, counts, 8, 7, 6, 5, 4, 3, 2, 1)
	pullGET(t, h, viewer, "pulls?q=%23101&status=tracking", "", 200).check(t, 1, pullCounts(1, 1, 0, 0), 1)
	for _, q := range []string{"CAFÉ", overlapID(1), "ISSUE", "#701"} {
		pullGET(t, h, viewer, "v1/pulls?q="+url.QueryEscape(q), "", 200).check(t, 1, pullCounts(1, 0, 0, 0), 1)
	}
	pullGET(t, h, fixtureRoot, "pulls?q=checkout", "", 200).check(t, 8, counts, 8, 7, 6, 5, 4, 3, 2, 1)
	if before != accountHTTP(t, h, fixtureRoot, "access", "", 200) {
		t.Fatal("read-only queries modified access or audit")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	_, h = start()
	after := pullGET(t, h, viewer, "v1/pulls", "", 200)
	after.check(t, 8, counts, 8, 7, 6, 5, 4, 3, 2, 1)
	var me struct{ ID string }
	if json.Unmarshal([]byte(accountHTTP(t, h, viewer, "access/me", "", 200)), &me) != nil || me.ID == "" {
		t.Fatal("missing reader identity after restart")
	}
	accountHTTP(t, h, fixtureRoot, "access/tokens/"+me.ID+"/revoke", "{}", 200)
	pullGET(t, h, viewer, "pulls", after.tag, 401)
}

func TestPullPaginationHTTP(t *testing.T) {
	_, h := pullVolume(t, "live")()
	a, b := pullGrant(t, h, "viewer"), pullGrant(t, h, "viewer")
	const page = "pulls?limit=3"
	first := pullGET(t, h, a, page, "", 200)
	counts := pullCounts(1, 5, 1, 1)
	first.check(t, 8, counts, 8, 7, 6)
	if first.Limit != 3 || first.Next == "" {
		t.Fatal("missing cursor")
	}
	next := page + "&cursor=" + url.QueryEscape(first.Next)
	second := pullGET(t, h, a, "v1/"+next, first.tag, 200)
	second.check(t, 8, counts, 5, 4, 3)
	if second.Next == "" || first.state != second.state {
		t.Fatal("wrong generation")
	}
	pullGET(t, h, a, next, second.tag, 304)
	last := pullGET(t, h, a, page+"&cursor="+url.QueryEscape(second.Next), second.tag, 200)
	last.check(t, 8, counts, 2, 1)
	if last.Next != "" {
		t.Fatal("cursor after last page")
	}
	pullGET(t, h, b, page, first.tag, 200)
	pullGET(t, h, b, next, second.tag, 409)
	pullGET(t, h, fixtureRoot, next, second.tag, 409)
	for _, param := range []string{"&q=work", "&status=attention", "&archived=false", "&repo=demo%2Fcheckout"} {
		pullGET(t, h, a, next+param, second.tag, 409)
	}
	pullGET(t, h, a, strings.Replace(next, "limit=3", "limit=4", 1), second.tag, 409)
	accountHTTP(t, h, a, strings.Replace(next, "pulls?", "tasks?", 1), "", 409)
	accountHTTP(t, h, fixtureRoot, "tasks/"+overlapID(6)+"/labels", `{"labels":["changed"]}`, 200)
	pullGET(t, h, a, next, second.tag, 409)
	if p := pullGET(t, h, a, page, first.tag, 200); p.state == first.state {
		t.Fatal("stale state after write")
	}
}

func TestPullQueryDemoAndErrorsHTTP(t *testing.T) {
	_, empty, _ := accountServer(t, fixtureRoot)
	pullGET(t, empty, fixtureRoot, "v1/pulls", "", 200).check(t, 0, pullCounts(0, 0, 0, 0))
	_, h := pullVolume(t, "demo")()
	p := pullGET(t, h, fixtureRoot, "pulls?limit=100", "", 200)
	p.check(t, 1, pullCounts(1, 0, 0, 0), 1)
	row := p.Pulls[0]
	if p.Mode != "demo" || p.Limit != 100 || row.Group != "tracking" || row.Number != 0 || row.Identity != "" || row.URL != "" {
		t.Fatal("demo draft exposed a real PR")
	}
	pullGET(t, h, fixtureRoot, "pulls?limit=1&q="+url.QueryEscape(strings.Repeat("测", 160)), "", 200)
	for _, prefix := range []string{"pulls", "v1/pulls"} {
		pullGET(t, h, "", prefix+"?limit=100", p.tag, 401)
		for _, bad := range []string{"status=", "repo=", "archived=", "q=", "limit=", "cursor=", "status=pr_open", "status=all&status=merged",
			"repo=invalid", "limit=0", "limit=01", "limit=101", "limit=-1", "limit=1&limit=1", "archived=True", "q=%00", "q=%FF", "q=%1F",
			"cursor=bad", "sort=created_at", "source=issue", "q=" + url.QueryEscape(strings.Repeat("测", 161)), "q=" + strings.Repeat("a", 4097)} {
			pullGET(t, h, fixtureRoot, prefix+"?"+bad, p.tag, 400)
		}
	}
}
