package pilot

import "testing"

// The console uses the preview endpoint with the frozen, keyed submission
// when a destination disappears after a transport error.
func TestBulkTasksReadOnlyRecovery(t *testing.T) {
	e, _ := liveHarness(t)
	_, actor, err := e.MintForRepos("bulk operator", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(key, title string) BulkTaskRequest {
		t.Helper()
		req := manualBatch(title, title)
		req.SkipDuplicates, req.IdempotencyKey = true, key
		quote, err := e.BulkTasks(actor, req, true)
		if err != nil || !quote.Ready || quote.PreviewID == "" {
			t.Fatal(quote, err)
		}
		req.PreviewID = quote.PreviewID
		return req
	}
	sent := prepare("submitted-batch-0001", "admitted")
	receipt, err := e.BulkTasks(actor, sent, false)
	if err != nil || receipt.Created != 1 || receipt.Skipped != 1 {
		t.Fatal(receipt, err)
	}
	missing := prepare("unsubmitted-batch-0002", "not submitted")
	check := func(engine *Engine, disabled bool) {
		t.Helper()
		before := digest(engine.db)
		replay, err := engine.BulkTasks(actor, sent, true)
		if err != nil || !replay.Replayed || replay.BatchID != receipt.BatchID || digest(replay.Items) != digest(receipt.Items) {
			t.Fatal("lost receipt", replay, err)
		}
		for _, tc := range []struct {
			who AccessEntry
			req BulkTaskRequest
		}{{actor, missing}, {AdminEntry(), sent}} {
			quote, err := engine.BulkTasks(tc.who, tc.req, true)
			if err != nil || quote.Replayed || quote.Created != 0 || quote.BatchID != "" || quote.PreviewID == "" ||
				tc.who.ID == actor.ID && quote.Ready == disabled {
				t.Fatal("expected preview only", quote, err)
			}
		}
		if digest(engine.db) != before {
			t.Fatal("checking a receipt changed the persisted state")
		}
	}
	check(e, false)
	applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
	check(e, true)
	restarted, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	check(restarted, true)
	applyPolicy(t, restarted, `{"disabled_repos":[]}`)
	check(restarted, false)
	if err := restarted.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	if result, err := restarted.BulkTasks(actor, sent, true); err != ErrBulkForbidden || result.BatchID != "" || len(result.Items) != 0 {
		t.Fatal("revoked operator received a receipt", result, err)
	}
}
