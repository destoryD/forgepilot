package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func readTestOverlap(t *testing.T, e *Engine, job *Task) *PublicationOverlap {
	t.Helper()
	out, err := e.TaskDetail(AdminEntry(), job.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Overlap *PublicationOverlap `json:"publication_overlap"`
	}
	if json.Unmarshal(out.Body, &view) != nil {
		t.Fatal("bad detail")
	}
	return view.Overlap
}

// The shared recorder always modifies src/y. Tests which need two PRs
// must pass through the same confirmation the running service requires.
func approveTestOverlap(t *testing.T, e *Engine, task *Task) {
	t.Helper()
	view := readTestOverlap(t, e, task)
	if task.Status != "awaiting_approval" || view == nil || view.Total != 1 || view.Blocked || !accessDigest.MatchString(view.Revision) ||
		view.Items[0].Kind != "pull" || !slices.Equal(view.Items[0].Paths, []string{"src/y"}) {
		t.Fatalf("missing open PR conflict %s %+v", task.Status, view)
	}
	if err := e.Decide(task.ID, task.ApprovalID, "approve", ""); !errors.Is(err, errOverlapChanged) {
		t.Fatal("missing confirmation", err)
	}
	if err := e.DecideWithOverlap(AdminEntry(), task.ID, task.ApprovalID, "approve", "", OverlapConfirmation{view.Revision, true}); err != nil {
		t.Fatal(err)
	}
}

type alternateWriter struct {
	*recorder
	path, value string
}

func (w alternateWriter) Propose(context.Context, agent.Task) (agent.Proposal, error) {
	return agent.Proposal{Summary: "independent update", Changes: map[string]string{w.path: w.value}, Usage: agent.Usage{Input: 100}}, nil
}

func neighboringApprovals(t *testing.T, same bool) (*Engine, *recorder, *Task, *Task) {
	t.Helper()
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	a := e.db.Tasks[0]
	if !e.step(t.Context()) || a.Status != "awaiting_approval" || readTestOverlap(t, e, a) != nil {
		t.Fatal("first approval")
	}
	applyPolicy(t, e, `{"require_approval":false}`)
	if err := e.Create(a.Repo, "different task", ""); err != nil {
		t.Fatal(err)
	}
	b := e.db.Tasks[0]
	if !same {
		e.models = alternateWriter{f, "src/y", "second version"}
		check := e.test
		e.test = func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
			if files["src/y"] == "second version" {
				return "", nil
			}
			return check(ctx, image, cmd, files)
		}
	}
	if !e.step(t.Context()) || b.Status != "awaiting_approval" || len(f.publications) != 0 || len(e.db.Pending) != 2 || e.db.PRs != 0 {
		t.Fatal("auto publication bypassed conflict", b.Status, b.Error)
	}
	callSnapshot(t, e)
	return e, f, a, b
}

func TestPublicationOverlapConcurrentReviewAndRecovery(t *testing.T) {
	e, f, a, b := neighboringApprovals(t, false)
	confirms := make([]func() error, 2)
	for i, task := range []*Task{a, b} {
		q := readTestOverlap(t, e, task)
		if q == nil || q.Blocked || len(q.Items) != 1 || q.Items[0].Kind != "approval" || q.Items[0].SamePatch || !accessDigest.MatchString(q.Revision) {
			t.Fatal(q)
		}
		id, approval := task.ID, task.ApprovalID
		confirms[i] = func() error {
			return e.DecideWithOverlap(AdminEntry(), id, approval, "approve", "", OverlapConfirmation{q.Revision, true})
		}
	}
	start := make(chan struct{})
	got := make(chan error, 2)
	for _, run := range confirms {
		go func() { <-start; got <- run() }()
	}
	close(start)
	first, second := <-got, <-got
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, errOverlapBlocked) {
		t.Fatal("expected one authorization", first, second)
	}
	if len(e.db.Access.Audit) != 1 || e.db.Access.Audit[0].Action != "publication.overlap" || len(f.publications) != 0 || len(e.db.Proofs) != 1 {
		t.Fatal("non-atomic")
	}
	if a.Status != "queued" {
		a, b = b, a
	}
	remaining := readTestOverlap(t, e, b)
	if b.Status != "awaiting_approval" || remaining == nil || !remaining.Blocked || remaining.Revision != "" || remaining.Items[0].Kind != "publishing" {
		t.Fatal("second approval", remaining)
	}
	x, fx := bootCallSnapshot(t, e, callSnapshot(t, e))
	cost := x.db.Spent
	if !x.step(t.Context()) || len(fx.publications) != 1 || len(fx.requested) != 0 || x.db.Spent != cost || x.find(a.ID).Status != "pr_open" || x.step(t.Context()) {
		t.Fatal("approved journal recovery")
	}
	other := x.find(b.ID)
	q := readTestOverlap(t, x, other)
	if q == nil || q.Blocked || q.Items[0].Kind != "pull" || q.Items[0].PR != 9 {
		t.Fatal("missing published reference", q)
	}
	fx.status = taskSignal(x.find(a.ID), "merged", "")
	if err := x.SyncPRs(t.Context(), a.ID); err != nil || readTestOverlap(t, x, other) != nil {
		t.Fatal("terminal PR not released", err)
	}
	if err := x.DecideWithOverlap(AdminEntry(), other.ID, other.ApprovalID, "approve", "", OverlapConfirmation{q.Revision, true}); !errors.Is(err, errOverlapChanged) {
		t.Fatal("stale evidence", err)
	}
	if err := x.Decide(other.ID, other.ApprovalID, "approve", ""); err != nil || !x.step(t.Context()) || len(fx.publications) != 2 || x.db.Spent != cost {
		t.Fatal("no-conflict flow", err)
	}
	callSnapshot(t, x)
}

func TestPublicationOverlapIdenticalProposalsRequireRejection(t *testing.T) {
	e, f, a, b := neighboringApprovals(t, true)
	for _, job := range []*Task{a, b} {
		conflict := readTestOverlap(t, e, job)
		if conflict == nil || !conflict.Blocked || conflict.Revision != "" || !conflict.Items[0].SamePatch {
			t.Fatal(conflict)
		}
		if !errors.Is(e.DecideWithOverlap(AdminEntry(), job.ID, job.ApprovalID, "approve", "", OverlapConfirmation{strings.Repeat("e", 64), true}), errOverlapBlocked) {
			t.Fatal("overrode duplicate")
		}
	}
	if err := e.Decide(a.ID, a.ApprovalID, "reject", "same change"); err != nil {
		t.Fatal(err)
	}
	if readTestOverlap(t, e, b) != nil || e.Decide(b.ID, b.ApprovalID, "approve", "") != nil || !e.step(t.Context()) || len(f.publications) != 1 || a.Status != "failed" || b.Status != "pr_open" {
		t.Fatal("duplicate resolution")
	}
	callSnapshot(t, e)
}

func TestPublicationOverlapExcludesUnrelatedWork(t *testing.T) {
	for _, mode := range []string{"other-repo", "other-base", "other-file", "merged", "closed", "failed-without-pr", "cancelled-with-original", "failed-with-original", "archived-pr"} {
		t.Run(mode, func(t *testing.T) {
			e, f := liveHarness(t)
			parent := e.db.Tasks[0]
			if !e.step(t.Context()) || parent.Status != "pr_open" {
				t.Fatal("missing first PR")
			}
			guard := false
			switch mode {
			case "other-repo":
				parent.Repo = "other/checkout"
			case "other-base":
				parent.Base = "other"
			case "other-file":
				parent.PathInfo.Published = []string{"src/another"}
			case "merged", "closed":
				parent.Status = mode
			case "failed-without-pr":
				parent.Status, parent.Number, parent.PR, parent.Head = "failed", 0, "", ""
				delete(e.db.Bindings, parent.ID)
			default:
				guard = true
				parent.Status = "failed"
				if mode == "cancelled-with-original" {
					parent.Status = "cancelled"
				}
				parent.Archived = mode == "archived-pr"
				parent.Files = []string{"src/other"}
			}
			if err := e.Create("demo/checkout", "more work", ""); err != nil || !e.step(t.Context()) {
				t.Fatal(err)
			}
			job := e.db.Tasks[0]
			if guard {
				if len(f.publications) != 1 {
					t.Fatal("unguarded")
				}
				approveTestOverlap(t, e, job)
			} else if job.Status != "pr_open" || len(f.publications) != 2 {
				t.Fatal("unrelated work blocked", job.Status, job.Error)
			}
		})
	}
}

func TestPublicationOverlapStaleApprovalAndSaveFailure(t *testing.T) {
	for _, mode := range []string{"config", "restart", "published-head", "write", "grant", "rollback", "blocked-proof"} {
		t.Run(mode, func(t *testing.T) {
			e, _, a, b := neighboringApprovals(t, false)
			actor := AdminEntry()
			if mode == "grant" {
				_, token, err := e.MintForRepos("review", "approver", 1, []string{a.Repo})
				if err != nil {
					t.Fatal(err)
				}
				actor = token
			}
			if mode == "published-head" {
				b.Number, b.PR, b.Head = 18, "link", "previous"
			}
			q := e.overlapDetailLocked(actor, a)
			if q == nil || q.Revision == "" {
				t.Fatal(q)
			}
			old := a.ApprovalID
			before := digest(a)
			switch mode {
			case "config":
				applyPolicy(t, e, `{"workers":4}`)
			case "restart":
				e, _ = bootCallSnapshot(t, e, callSnapshot(t, e))
				a = e.find(a.ID)
			case "published-head":
				b.Head = "changed"
			case "write":
				e.path = t.TempDir() + "/missing/live.json"
			case "grant":
				if err := e.RevokeToken(actor.ID); err != nil {
					t.Fatal(err)
				}
			case "rollback":
				prev := e.revision()
				applyPolicy(t, e, `{"workers":4}`)
				if err := e.UpdateSettings(SettingsPatch{Revision: e.revision(), Rollback: prev}); err != nil {
					t.Fatal(err)
				}
			case "blocked-proof":
				b.Status = "failed"
				b.ApprovalID = ""
				e.db.Proofs[b.ID] = forge.PublicationProof{Stage: "legacy", Digest: b.JournalDigest}
			}
			if err := e.DecideWithOverlap(actor, a.ID, old, "approve", "", OverlapConfirmation{q.Revision, true}); err == nil || digest(a) != before || a.ApprovalID != old || e.db.Proofs[a.ID].Stage != "" {
				t.Fatal("partially committed or accepted stale view", err)
			}
			if mode == "write" && (e.fault == nil || e.db.Access != nil && len(e.db.Access.Audit) > 0) {
				t.Fatal("saved confirmation on failure")
			}
		})
	}
}

func TestPublicationOverlapBindsUnshownPaths(t *testing.T) {
	e, _, a, b := neighboringApprovals(t, false)
	pub, other := e.db.Pending[a.ID], e.db.Pending[b.ID]
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("src/%d", i)
		pub.Changes[name] = "new"
		if i < 7 {
			other.Changes[name] = "different"
		}
	}
	one := e.overlapDetailLocked(AdminEntry(), a)
	delete(other.Changes, "src/6")
	other.Changes["src/7"] = "different"
	two := e.overlapDetailLocked(AdminEntry(), a)
	if one == nil || two == nil || one.Revision == "" || one.Revision == two.Revision || !slices.Equal(one.Items[0].Paths, two.Items[0].Paths) || one.Items[0].Shared != 8 {
		t.Fatal(one, two)
	}
	for _, mode := range []string{"summary", "report", "full"} {
		v, err := e.StateView(AdminEntry(), mode, "")
		if err != nil || bytes.Contains(v.Body, []byte("publication_overlap")) || bytes.Contains(v.Body, []byte(one.Revision)) {
			t.Fatal("leaked preview", mode, err)
		}
	}
}

func TestPublicationOverlapHistoricalRepoCasing(t *testing.T) {
	e, f, a, b := neighboringApprovals(t, false)
	b.Repo = "Demo/Checkout"
	view := readTestOverlap(t, e, a)
	if view == nil || !view.Hidden || !view.Blocked || view.Total != 0 || len(view.Items) != 0 || view.Revision != "" {
		t.Fatalf("historical alias leaked or omitted: %+v", view)
	}
	if !errors.Is(e.Decide(a.ID, a.ApprovalID, "approve", ""), errOverlapBlocked) || len(f.publications) != 0 {
		t.Fatal("case variation bypassed published-file protection")
	}
}

func TestPublicationOverlapCorrectionRetainsEarlierFiles(t *testing.T) {
	e, _, a, b := neighboringApprovals(t, false)
	b.Number, b.PR, b.Head = 9, "link", "head"
	b.PathInfo.Published = []string{"src/y", "src/old"}
	pub := e.db.Pending[a.ID]
	pub.Changes["src/old"] = "a new value"
	check := func(kind string, want []string) {
		t.Helper()
		view := readTestOverlap(t, e, a)
		if view == nil || view.Total != 1 || view.Blocked || len(view.Items) != 1 ||
			view.Items[0].Kind != kind || view.Items[0].PR != 9 || !slices.Equal(view.Items[0].Paths, want) {
			t.Fatal("missed overlap during PR correction", view)
		}
	}
	check("approval", []string{"src/old", "src/y"})
	b.PathInfo.Published = []string{"src/old"}
	check("approval", []string{"src/old", "src/y"})
	if err := e.Decide(b.ID, b.ApprovalID, "reject", "restore published change"); err != nil {
		t.Fatal(err)
	}
	check("pull", []string{"src/old"})
}

func TestPublicationOverlapBusyPatchStopsPaidRetries(t *testing.T) {
	e, f := liveHarness(t)
	first := e.db.Tasks[0]
	if err := e.Create(first.Repo, "second request", ""); err != nil {
		t.Fatal(err)
	}
	second := e.db.Tasks[0]
	test := e.test
	waiting, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e.test = func(ctx context.Context, image string, args []string, files map[string]string) (string, error) {
		if len(f.requested) != 1 {
			return "", errors.New("second task reached sandbox")
		}
		close(waiting)
		select {
		case <-release:
			return test(ctx, image, args, files)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	sub, job := callJob(t, e)
	go func() {
		defer close(done)
		e.work(t.Context(), sub, job)
	}()
	defer func() {
		if release != nil {
			close(release)
			<-done
		}
	}()
	select {
	case <-waiting:
	case <-done:
		t.Fatal("first task did not enter sandbox")
	case <-time.After(10 * time.Second):
		t.Fatal("sandbox not started")
	}
	if !e.busy(second, []string{"src/y/child.go"}) || e.busy(second, []string{"src/y.go"}) {
		t.Fatal("claim ignores file/directory boundary")
	}
	if !e.step(t.Context()) || second.Status != "failed" || second.Error != errBusyPatch.Error() ||
		second.Attempt != 1 || second.Max <= second.Attempt || second.Cost <= 0 || len(f.requested) != 2 ||
		second.Diff != "" || len(second.Files) != 0 || len(e.db.Pending) != 0 || e.step(t.Context()) {
		t.Fatal("unexpected retry, receipt, or sandbox", second.Status, second.Error, second.Cost, len(f.requested))
	}
	close(release)
	<-done
	release = nil
	if first.Status != "pr_open" || len(f.publications) != 1 || len(e.active) != 0 || e.reserved != 0 {
		t.Fatal("prior task disturbed")
	}
	e.test = test
	x, fx := bootCallSnapshot(t, e, callSnapshot(t, e))
	if x.step(t.Context()) || x.db.Spent != e.db.Spent || x.find(second.ID).Status != "failed" || len(fx.requested) != 0 {
		t.Fatal("unexpected generation after restart")
	}
	if err := x.Action(second.ID, "retry"); err != nil || !x.step(t.Context()) || len(fx.requested) != 1 || len(fx.publications) != 0 {
		t.Fatal("manual retry failed or bypassed review", err)
	}
	approveTestOverlap(t, x, x.find(second.ID))
}

func TestPublicationOverlapTreeConflict(t *testing.T) {
	for _, pair := range [][2]string{{"src/new", "src/new/child.go"}, {"src/new/child.go", "src/new"}} {
		e, f := liveHarness(t)
		if _, err := checkPatch(e.cfg, e.cfg.Repos[0], nil, map[string]string{pair[0]: "file", pair[1]: "child"}); err == nil {
			t.Fatal("same patch would create an impossible tree")
		}
		a := e.db.Tasks[0]
		e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
		e.models = alternateWriter{f, pair[0], "first change"}
		if !e.step(t.Context()) || a.Status != "pr_open" {
			t.Fatal("independent proposal", a.Error)
		}
		if err := e.Create(a.Repo, "different task", ""); err != nil {
			t.Fatal(err)
		}
		b := e.db.Tasks[0]
		e.models = alternateWriter{f, pair[1], "second change"}
		if !e.step(t.Context()) || len(f.publications) != 1 || b.Status != "awaiting_approval" {
			t.Fatal("conflicting paths were published")
		}
		v := readTestOverlap(t, e, b)
		if v == nil || !v.Blocked || v.Revision != "" || len(v.Items) != 1 || !v.Items[0].TreeConflict ||
			!slices.Equal(v.Items[0].Paths, []string{pair[1]}) || !errors.Is(e.Decide(b.ID, b.ApprovalID, "approve", ""), errOverlapBlocked) {
			t.Fatal("file/directory conflict can be bypassed", v)
		}
		callSnapshot(t, e)
	}
}

// Same repository, every PR at the 50-file limit, no shared paths. A
// detail read runs under the scheduler lock, so include the full walk.
func BenchmarkPublicationOverlap(b *testing.B) {
	e := &Engine{}
	e.db.Mode = "live"
	p := forge.Publication{Changes: map[string]string{}}
	for n := range 50 {
		p.Changes[fmt.Sprintf("src/order/%02d/edit.go", n)] = "new"
	}
	for i := range 1000 {
		peer := &Task{ID: fmt.Sprintf("%016x", i), Repo: "demo/checkout", Base: "main", Number: i + 1, Status: "pr_open"}
		for n := range 50 {
			peer.PathInfo.Published = append(peer.PathInfo.Published, fmt.Sprintf("src/order/%02d/%04d.go", n, i))
		}
		e.db.Tasks = append(e.db.Tasks, peer)
	}
	t := &Task{ID: "ffffffffffffffff", Repo: "demo/checkout", Base: "main", Status: "awaiting_approval"}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if e.publicationOverlapLocked(AdminEntry(), t, p) != nil {
			b.Fatal("false overlap")
		}
	}
}
