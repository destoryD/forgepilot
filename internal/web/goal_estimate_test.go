package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

const estimateBody = `{"repo":"demo/checkout","expected_base":"main","title":"Private settlement","steps":[{"title":"Invoice"},{"title":"Payment"},{"title":"Reconcile","depends_on":[2,1]}]}`

func TestEstimateGoalHTTP(t *testing.T) {
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, fixtureRoot)
	op, grant, err := e.MintForRepos("ops", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := e.MintToken("reader", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	preview := func(path string) pilot.GoalEstimate {
		t.Helper()
		body := accountHTTP(t, h, op, path, estimateBody, 200)
		var quote pilot.GoalEstimate
		if json.Unmarshal([]byte(body), &quote) != nil || !goalPreviewID.MatchString(quote.PreviewID) ||
			quote.Mode != "demo" || quote.Base != "main" || quote.Day == "" || quote.AttemptUSD != 0 ||
			quote.Blocked != 0 || quote.Steps == nil {
			t.Fatal("invalid estimate", body)
		}
		for _, forbidden := range []string{"Private", "Reconcile", "demo/", "title", "description", "depends_on", "model", "provider"} {
			if strings.Contains(body, forbidden) {
				t.Fatal("unexpected plan or configuration details", forbidden)
			}
		}
		return quote
	}
	_, before := e.AccessList()
	path := "goals/estimate"
	for _, endpoint := range []string{path, "v1/" + path} {
		accountHTTP(t, h, "", endpoint, estimateBody, 401)
		accountHTTP(t, h, reader, endpoint, estimateBody, 403)
		accountHTTP(t, h, op, endpoint, strings.Replace(estimateBody, "checkout", "private", 1), 403)
		accountHTTP(t, h, op, endpoint, strings.Replace(estimateBody, "main", "old", 1), 409)
		accountHTTP(t, h, op, endpoint, strings.Replace(estimateBody, "[2,1]", "[3]", 1), 409)
		accountHTTP(t, h, op, endpoint, strings.Repeat(" ", 128<<10)+estimateBody, 413)
		for _, extra := range []string{`"preview_id":null`, `"expected_base":"main"`, `"route":1`, `"title":"first"`} {
			accountHTTP(t, h, op, endpoint, "{"+extra+","+estimateBody[1:], 400)
		}
	}
	q := preview(path)
	if q.Existing || len(q.Steps) != 3 || q.Remaining != cfg.Daily || q.Steps[2].Step != 3 ||
		q.Steps[2].Complexity != "complex" || preview("v1/"+path).PreviewID != q.PreviewID {
		t.Fatal("incorrect step order, route or quota", q)
	}
	if _, after := e.AccessList(); len(after) != len(before) {
		t.Fatal("read-only preview wrote to audit")
	}
	for _, value := range []string{`null`, `""`, `42`, `"bad"`, `"` + strings.Repeat("A", 64) + `"`} {
		accountHTTP(t, h, op, "goals", `{"preview_id":`+value+","+estimateBody[1:], 400)
	}
	commit := `{"preview_id":"` + q.PreviewID + `",` + estimateBody[1:]
	accountHTTP(t, h, fixtureRoot, "goals", commit, 409)
	accountHTTP(t, h, op, "goals", strings.Replace(commit, "Invoice", "Changed", 1), 409)
	if !strings.Contains(accountHTTP(t, h, op, "v1/goals", commit, 200), `"created":true`) ||
		!strings.Contains(accountHTTP(t, h, op, "goals", commit, 200), `"created":false`) {
		t.Fatal("same confirmation must only create once")
	}
	if replay := preview(path); !replay.Existing || len(replay.Steps) != 0 || replay.Remaining != cfg.Daily-3 {
		t.Fatal("replay quoted new work", replay)
	}
	if err := e.RevokeToken(grant.ID); err != nil {
		t.Fatal(err)
	}
	accountHTTP(t, h, op, path, estimateBody, 401)
	accountHTTP(t, h, op, "goals", commit, 401)
}

func TestEstimateGoalBlockedRouteHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://model.invalid/v1", "writer"
	cfg.InputPrice, cfg.OutputPrice = 2, 10
	cfg.Repos = []pilot.Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"src/"}, Image: "fixture", Command: []string{"check"}}}
	cfg.ModelRoutes = []pilot.ModelRoute{{Source: "goal", Complexity: "complex", MaxAttemptUSD: .001,
		Main: &pilot.ModelTarget{Model: "project-writer"}}}
	e := openTokenHistoryEngine(t, cfg, func(*http.Request) (*http.Response, error) {
		t.Fatal("goal estimates may not dispatch model calls")
		return nil, nil
	})
	h := Handler(e, fixtureRoot)
	var q pilot.GoalEstimate
	body := accountHTTP(t, h, fixtureRoot, "goals/estimate", estimateBody, 200)
	if json.Unmarshal([]byte(body), &q) != nil || q.Blocked != 1 || q.AttemptUSD <= 0 ||
		len(q.Steps) != 3 || !q.Steps[2].Blocked || q.Steps[2].MatchedRoute != 1 {
		t.Fatal("missing dependency-sensitive route estimate", body)
	}
	commit := `{"preview_id":"` + q.PreviewID + `",` + estimateBody[1:]
	accountHTTP(t, h, fixtureRoot, "goals", commit, 409)
	var board pilot.GoalBoard
	if json.Unmarshal([]byte(accountHTTP(t, h, fixtureRoot, "goals", "", 200)), &board) != nil ||
		len(board.Goals) != 0 || board.Remaining != cfg.Daily {
		t.Fatal("blocked confirmation consumed task quota")
	}
}
