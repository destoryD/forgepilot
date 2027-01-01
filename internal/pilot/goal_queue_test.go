package pilot

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func queueGoalFixture(t *testing.T, e *Engine, title string) GoalProgress {
	t.Helper()
	id, created, err := e.CreateGoal(GoalRequest{Repo: "demo/checkout", Title: title, Steps: []GoalStep{
		{Title: "dependent", DependsOn: []int{3}}, {Title: "independent"}, {Title: "parent"},
		{Title: "delayed"}, {Title: "ordinary"},
	}})
	if err != nil || !created {
		t.Fatal("create goal", err)
	}
	g := e.GoalBoard().Goals[0]
	if g.ID != id || len(g.QueueRevision) != 64 || strings.Trim(g.QueueRevision, "0123456789abcdef") != "" {
		t.Fatal("missing administrator queue revision")
	}
	return g
}

func queueGoalSelection(g GoalProgress, action string, steps ...int) GoalQueueRequest {
	req := GoalQueueRequest{GoalID: g.ID, Revision: g.QueueRevision, Action: action}
	for _, step := range steps {
		req.IDs = append(req.IDs, g.Steps[step-1].ID)
	}
	return req
}

func applyGoalSelection(t *testing.T, e *Engine, actor AccessEntry, req GoalQueueRequest) {
	t.Helper()
	_, before := e.AccessList()
	n, err := e.UpdateGoalQueue(actor, req)
	if err != nil || n != len(req.IDs) {
		t.Fatalf("%s changed %d of %d steps: %v", req.Action, n, len(req.IDs), err)
	}
	_, events := e.AccessList()
	if len(events) != len(before)+1 || events[0].Action != "goals."+req.Action ||
		events[0].Actor != actor.ID || events[0].Target != req.GoalID || !slices.Equal(events[1:], before) {
		t.Fatalf("expected one %s audit for the selected goal", req.Action)
	}
}

func rejectGoalSelection(t *testing.T, e *Engine, actor AccessEntry, req GoalQueueRequest, want error) {
	t.Helper()
	tag, _ := e.Changes()
	before := digest(e.db)
	n, err := e.UpdateGoalQueue(actor, req)
	after, _ := e.Changes()
	if n != 0 || !errors.Is(err, want) || tag != after || digest(e.db) != before {
		t.Fatalf("expected atomic rejection of %s with %v, got %d changes, %v", req.Action, want, n, err)
	}
}

func TestGoalQueueDispatchAfterRestart(t *testing.T) {
	e := offline(t)
	applyPolicy(t, e, `{"daily_prs":6}`) // Five goal steps plus the older task.
	older := addManual(t, e, "already waiting")
	g := queueGoalFixture(t, e, "ordered steps")
	root := AdminEntry()
	ids := g.Steps
	// Preserve the actual scheduler's delay while moving these tasks ahead
	// of the older manual task. Step 1 still needs the later step 3.
	deadline := now().Add(time.Hour)
	e.find(ids[3].ID).Next = deadline
	g = e.GoalBoard().Goals[0]
	for _, s := range g.Steps {
		if len(s.QueueActions) != 2 || !slices.Contains(s.QueueActions, "pause") || !slices.Contains(s.QueueActions, "prioritize") {
			t.Fatal("unexpected queue controls", s.QueueActions)
		}
	}
	applyGoalSelection(t, e, root, queueGoalSelection(g, "prioritize", 4, 3, 2, 1))
	prioritized := e.GoalBoard().Goals[0]
	for _, s := range prioritized.Steps[:4] {
		if !s.StatusPriority || !slices.Equal(s.QueueActions, []string{"pause"}) {
			t.Fatal("prioritized step still eligible", s.QueueActions)
		}
	}
	rejectGoalSelection(t, e, root, queueGoalSelection(prioritized, "prioritize", 5, 1), ErrGoalQueueStale)
	applyGoalSelection(t, e, root, queueGoalSelection(prioritized, "pause", 3, 1))
	paused := e.GoalBoard().Goals[0]
	for _, i := range []int{0, 2} {
		if !paused.Steps[i].Paused || !paused.Steps[i].StatusPriority || !slices.Equal(paused.Steps[i].QueueActions, []string{"resume"}) {
			t.Fatal("pause changed priority or offered an invalid action")
		}
	}
	old := queueGoalSelection(paused, "resume", 1, 3)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	x := accessDemo(t, e.defaults)
	defer x.Close()
	x.delay = 0
	restored := x.GoalBoard().Goals[0]
	if restored.QueueRevision == old.Revision || !restored.Steps[0].Waiting || !restored.Steps[2].Paused ||
		!x.find(ids[3].ID).Next.Equal(deadline) {
		t.Fatal("restart lost dependencies, pause or delay, or accepted a prior confirmation")
	}
	rejectGoalSelection(t, x, root, old, ErrGoalQueueStale)
	applyGoalSelection(t, x, root, queueGoalSelection(restored, "resume", 3, 1))
	for _, id := range []string{ids[1].ID, ids[2].ID, ids[0].ID, older.ID, ids[4].ID} {
		if x.find(id).Attempt != 0 || !x.step(t.Context()) || x.find(id).Status != "pr_open" {
			t.Fatalf("scheduler did not claim %s in plan order", id)
		}
	}
	delayed := x.find(ids[3].ID)
	if x.step(t.Context()) || delayed.Attempt != 0 || !delayed.Prioritized || !delayed.Next.Equal(deadline) {
		t.Fatal("priority bypassed backoff")
	}
	delayed.Next = time.Time{}
	if !x.step(t.Context()) || x.GoalBoard().Goals[0].QueueRevision != "" {
		t.Fatal("finished goal still offers controls")
	}
}

func TestGoalQueueAtomicSelection(t *testing.T) {
	e := offline(t)
	other := queueGoalFixture(t, e, "other")
	g := queueGoalFixture(t, e, "selected")
	root := AdminEntry()
	valid := queueGoalSelection(g, "pause", 1, 2)
	cross := queueGoalSelection(g, "pause", 1)
	cross.IDs = append(cross.IDs, other.Steps[1].ID)
	rejectGoalSelection(t, e, root, cross, ErrGoalQueueForbidden)
	for _, bad := range []GoalQueueRequest{
		queueGoalSelection(g, "pause"), queueGoalSelection(g, "pause", 1, 1), queueGoalSelection(g, "cancel", 1),
		{GoalID: "bad", Revision: g.QueueRevision, Action: "pause", IDs: valid.IDs},
		{GoalID: g.ID, Revision: strings.Repeat("A", 64), Action: "pause", IDs: valid.IDs},
		{GoalID: g.ID, Revision: g.QueueRevision, Action: "pause", IDs: []string{valid.IDs[0], "bad"}},
	} {
		rejectGoalSelection(t, e, root, bad, ErrGoalQueueFormat)
	}
	applyGoalSelection(t, e, root, queueGoalSelection(g, "pause", 1))
	paused := e.GoalBoard().Goals[0]
	rejectGoalSelection(t, e, root, queueGoalSelection(paused, "pause", 2, 1), ErrGoalQueueStale)
	rejectGoalSelection(t, e, root, queueGoalSelection(paused, "resume", 1, 2), ErrGoalQueueStale)
	rejectGoalSelection(t, e, root, queueGoalSelection(paused, "prioritize", 2, 1), ErrGoalQueueStale)
	// Put a task from this goal in front of the other goal, then race a
	// previously valid request with a real claim, without billing any model.
	applyGoalSelection(t, e, root, queueGoalSelection(paused, "prioritize", 2))
	old := queueGoalSelection(e.GoalBoard().Goals[0], "pause", 3, 2)
	ctx, job, ok := e.claim(t.Context())
	if !ok || job.ID != g.Steps[1].ID {
		t.Fatal("wrong claim")
	}
	running := e.GoalBoard().Goals[0]
	if len(running.Steps[1].QueueActions) != 0 || running.QueueRevision == old.Revision {
		t.Fatal("claimed task still controllable")
	}
	rejectGoalSelection(t, e, root, old, ErrGoalQueueStale)
	rejectGoalSelection(t, e, root, queueGoalSelection(running, "pause", 3, 2), ErrGoalQueueStale)
	if ctx.Err() != nil {
		t.Fatal("rejection cancelled worker")
	}
	e.work(t.Context(), ctx, job)
}

func TestGoalQueueConcurrentConfirmation(t *testing.T) {
	e := offline(t)
	queueGoalFixture(t, e, "shared")
	_, actor, err := e.MintForRepos("team", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	g := e.GoalsFor(actor).Goals[0]
	req := queueGoalSelection(g, "pause", 2, 3)
	unrelated := addManual(t, e, "other task")
	if e.Action(unrelated.ID, "pause") != nil || e.GoalsFor(actor).Goals[0].QueueRevision != req.Revision {
		t.Fatal("unrelated task revoked confirmation")
	}
	_, before := e.AccessList()
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 12)
	start := make(chan struct{})
	for range cap(done) {
		go func() {
			<-start
			copyReq := req
			copyReq.IDs = slices.Clone(req.IDs)
			n, err := e.UpdateGoalQueue(actor, copyReq)
			done <- result{n, err}
		}()
	}
	close(start)
	applied := 0
	for range cap(done) {
		got := <-done
		if got.err == nil && got.n == 2 {
			applied++
		} else if !errors.Is(got.err, ErrGoalQueueStale) || got.n != 0 {
			t.Error("unexpected concurrent outcome", got.n, got.err)
		}
	}
	_, after := e.AccessList()
	next := e.GoalsFor(actor).Goals[0]
	if applied != 1 || len(after) != len(before)+1 || after[0].Actor != actor.ID || after[0].Target != g.ID ||
		after[0].Action != "goals.pause" || !next.Steps[1].Paused || !next.Steps[2].Paused {
		t.Fatal("expected one change and one audit for concurrent confirmations")
	}
	rejectGoalSelection(t, e, actor, req, ErrGoalQueueStale)
	resume := queueGoalSelection(next, "resume", 2, 3)
	if err := e.Action(g.Steps[4].ID, "pause"); err != nil {
		t.Fatal(err)
	}
	rejectGoalSelection(t, e, actor, resume, ErrGoalQueueStale)
	resume = queueGoalSelection(e.GoalsFor(actor).Goals[0], "resume", 2, 3)
	applyPolicy(t, e, `{"workers":3}`)
	rejectGoalSelection(t, e, actor, resume, ErrGoalQueueStale)
	applyGoalSelection(t, e, actor, queueGoalSelection(e.GoalsFor(actor).Goals[0], "resume", 2, 3))
}

func checkNoGoalQueueControls(t *testing.T, g GoalProgress) {
	t.Helper()
	if g.QueueRevision != "" {
		t.Fatal("a read-only view included a queue revision")
	}
	for _, step := range g.Steps {
		if len(step.QueueActions) != 0 {
			t.Fatal("a read-only view offered queue actions")
		}
	}
}

func TestGoalQueuePermissions(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, Repo{Name: "demo/other", Base: "main", Paths: []string{"src/"}})
	e := accessDemo(t, cfg)
	defer e.Close()
	g := queueGoalFixture(t, e, "restricted")
	req := queueGoalSelection(g, "pause", 1, 2)
	for _, role := range []string{"viewer", "approver"} {
		_, actor, err := e.MintToken(role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		checkNoGoalQueueControls(t, e.GoalsFor(actor).Goals[0])
		rejectGoalSelection(t, e, actor, req, ErrGoalQueueForbidden)
	}
	_, other, err := e.MintForRepos("other", "operator", 1, []string{"demo/other"})
	if err != nil || len(e.GoalsFor(other).Goals) != 0 {
		t.Fatal("repository scope", err)
	}
	rejectGoalSelection(t, e, other, req, ErrGoalQueueForbidden)
	_, actor, err := e.MintForRepos("allowed", "operator", 1, []string{g.Repo})
	if err != nil {
		t.Fatal(err)
	}
	scoped := e.GoalsFor(actor).Goals[0]
	if scoped.QueueRevision == "" || scoped.QueueRevision == e.GoalBoard().Goals[0].QueueRevision ||
		!slices.Contains(scoped.Steps[0].QueueActions, "pause") {
		t.Fatal("operator needs a separate confirmation")
	}
	rejectGoalSelection(t, e, actor, req, ErrGoalQueueStale)
	req = queueGoalSelection(scoped, "pause", 1, 2)
	if err := e.RevokeToken(actor.ID); err != nil {
		t.Fatal(err)
	}
	rejectGoalSelection(t, e, actor, req, ErrAccountCredentials)
}

func TestGoalQueueSessionAndRepositoryChanges(t *testing.T) {
	e := offline(t)
	queueGoalFixture(t, e, "per-session confirmation")
	activateFixture(t, e)
	_, first := loginFixture(t, e, testPhrase)
	_, second := loginFixture(t, e, testPhrase)
	tag, a := freshGoalView(t, e, first, "")
	tag, b := freshGoalView(t, e, second, tag)
	req := queueGoalSelection(a.Goals[0], "pause", 2)
	rejectGoalSelection(t, e, second, req, ErrGoalQueueStale)
	if err := e.LogoutAccount(first, false); err != nil {
		t.Fatal(err)
	}
	rejectGoalSelection(t, e, first, req, ErrAccountCredentials)
	applyGoalSelection(t, e, second, queueGoalSelection(b.Goals[0], "pause", 2))
	tag, paused := freshGoalView(t, e, second, tag)
	req = queueGoalSelection(paused.Goals[0], "resume", 2)
	applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`)
	tag, disabled := freshGoalView(t, e, second, tag)
	checkNoGoalQueueControls(t, disabled.Goals[0])
	rejectGoalSelection(t, e, second, req, ErrGoalQueueStale)
	applyPolicy(t, e, `{"disabled_repos":[]}`)
	rejectGoalSelection(t, e, second, req, ErrGoalQueueStale)
	_, enabled := freshGoalView(t, e, second, tag)
	applyGoalSelection(t, e, second, queueGoalSelection(enabled.Goals[0], "resume", 2))
}

func TestGoalQueueStorageRollback(t *testing.T) {
	for _, action := range []string{"pause", "resume", "prioritize"} {
		t.Run(action, func(t *testing.T) {
			e := offline(t)
			addManual(t, e, "waiting outside the goal")
			g := queueGoalFixture(t, e, "save all or none")
			root := AdminEntry()
			if action == "resume" {
				applyGoalSelection(t, e, root, queueGoalSelection(g, "pause", 2, 3))
				g = e.GoalBoard().Goals[0]
			}
			req := queueGoalSelection(g, action, 3, 2)
			before := digest(e.db.Tasks)
			_, events := e.AccessList()
			e.path = filepath.Join(t.TempDir(), "missing", "state.json")
			n, err := e.UpdateGoalQueue(root, req)
			if n != 0 || !errors.Is(err, ErrGoalQueueUnavailable) {
				t.Fatal("failed write reported success or wrong error", n, err)
			}
			_, after := e.AccessList()
			board := e.GoalBoard()
			if !board.StorageFault || !board.Paused || digest(e.db.Tasks) != before || !slices.Equal(events, after) || e.step(t.Context()) {
				t.Fatal("failed write leaked changes to task order, flags or audit, or left dispatch enabled")
			}
			checkNoGoalQueueControls(t, board.Goals[0])
			rejectGoalSelection(t, e, root, req, ErrGoalQueueUnavailable)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			x := accessDemo(t, e.defaults)
			defer x.Close()
			_, restored := x.AccessList()
			if digest(x.db.Tasks) != before || !slices.Equal(events, restored) {
				t.Fatal("failed batch changed durable tasks or audit")
			}
		})
	}
}

func TestGoalQueueApprovedPublication(t *testing.T) {
	ctx := t.Context()
	e, f, parent, child := contextGoal(t)
	root := AdminEntry()
	applyPolicy(t, e, `{"require_approval":true}`)
	if !e.step(ctx) || parent.Status != "awaiting_approval" || len(f.requested) != 1 ||
		len(e.GoalBoard().Goals[0].Steps[0].QueueActions) != 0 {
		t.Fatal("a pending decision must not be queue controlled")
	}
	if err := e.Decide(parent.ID, parent.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	g := e.GoalBoard().Goals[0]
	journal := parent.JournalDigest
	if journal == "" || !g.Steps[0].QueuePublication || g.Steps[1].QueuePublication {
		t.Fatal("the queued publication must be distinguishable from ordinary work")
	}
	applyGoalSelection(t, e, root, queueGoalSelection(g, "pause", 1, 2))
	x := reopenPublication(t, e, f, f)
	if x.step(ctx) {
		t.Fatal("restarted a paused publication")
	}
	applyGoalSelection(t, x, root, queueGoalSelection(x.GoalBoard().Goals[0], "resume", 2))
	if x.step(ctx) {
		t.Fatal("resumed child bypassed its dependency")
	}
	applyGoalSelection(t, x, root, queueGoalSelection(x.GoalBoard().Goals[0], "resume", 1))
	if !x.step(ctx) || len(f.requested) != 1 || len(f.publications) != 1 ||
		digest(f.publications[0]) != journal || x.find(parent.ID).Status != "pr_open" {
		t.Fatal("did not publish exactly the approved patch without repeating generation")
	}
	if x.step(ctx) || x.find(child.ID).Attempt != 0 {
		t.Fatal("child started before merge")
	}
	f.status = taskSignal(x.find(parent.ID), "merged", "")
	if err := x.SyncPRs(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if !x.step(ctx) || x.find(child.ID).Status != "awaiting_approval" || len(f.requested) != 2 {
		t.Fatal("child must run and seek its own approval after merge")
	}
}
