package pilot

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type terminalCorrectionFixture struct {
	*scriptedPublisher
	read              func()
	status            forge.Status
	err               error
	lookups, requests int
}

// Model generates a file absent from the original PR. A stale correction
// must never attribute that path to the merged tree or dependent tasks.
func (f *terminalCorrectionFixture) Propose(context.Context, agent.Task) (agent.Proposal, error) {
	return agent.Proposal{Summary: "new proposal", Changes: map[string]string{"src/new.go": "replacement"}, Usage: agent.Usage{Input: 100}}, nil
}

func (f *terminalCorrectionFixture) PullIdentity(ctx context.Context, repo string, number int) (forge.Status, error) {
	f.lookups++
	if f.read != nil {
		f.read()
	}
	if _, ok := ctx.Deadline(); !ok || repo != "demo/checkout" || number != 9 {
		return forge.Status{}, errors.New("wrong target or no deadline")
	}
	return f.status, f.err
}

func correctionConflict(t *testing.T, replay bool) (*Engine, *terminalCorrectionFixture, *Task) {
	t.Helper()
	e, recorder, task := queuedCorrection(t)
	task.Head = strings.Repeat("b", 40)
	recorder.status = taskSignal(task, "failed", "please fix")
	recorder.status.BaseSHA = strings.Repeat("a", 40)
	f := &terminalCorrectionFixture{scriptedPublisher: &scriptedPublisher{recorder: recorder}, status: taskSignal(task, "merged", "")}
	f.status.BaseSHA = strings.Repeat("e", 40) // the original PR merged and advanced the base
	f.publish = func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
		f.requests++
		if p.ExpectedPR != 9 || p.ExpectedHead != task.Head || q != (forge.PublicationProof{}) {
			t.Fatal("not a fresh correction")
		}
		return forge.Pull{}, forge.ErrPublicationConflict
	}
	e.forge, e.models = f, f
	e.test = func(context.Context, string, []string, map[string]string) (string, error) { return "", nil }
	if replay {
		applyPolicy(t, e, `{"require_approval":true}`)
		if !e.step(t.Context()) || task.Status != "awaiting_approval" || e.Decide(task.ID, task.ApprovalID, "approve", "") != nil {
			t.Fatalf("failed to approve correction: %+v", task)
		}
		e = reopenPublication(t, e, f, f)
		task = e.find(task.ID)
	}
	return e, f, task
}

func TestUnsentCorrectionTerminal(t *testing.T) {
	for _, mode := range []string{"automatic", "approved"} {
		for _, outcome := range []string{"merged", "closed"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				replay := mode == "approved"
				e, f, task := correctionConflict(t, replay)
				f.status.State = outcome
				previous, before, cost := task.Head, task.PR, task.Cost
				var crash []byte
				f.read = func() {
					crash = publicationSnapshot(t, e, task.ID, forge.PublicationProof{Stage: "ready", Digest: task.JournalDigest})
				}
				if !e.step(t.Context()) || task.Status != outcome || f.requests != 1 || f.lookups != 1 ||
					task.Head != previous || task.PR != before || task.Number != 9 || e.db.Bindings[task.ID] != (PullIdentity{17, 123}) ||
					task.Diff != "" || task.JournalDigest != "" || !slices.Equal(task.Files, []string{"src/y"}) ||
					!slices.Equal(task.PathInfo.Published, task.Files) || !strings.Contains(task.Summary, "未发布") ||
					len(e.db.Proofs)+len(e.db.Pending) != 0 || e.db.Spent != task.Cost || e.db.PRs != 1 {
					t.Fatalf("wrong original PR result %+v", task)
				}
				h := e.db.History[task.ID]
				a := h[len(h)-1]
				if a.Replay != replay || a.PRRechecked || a.PR != 9 || a.Status != outcome || a.Summary != task.Summary ||
					task.Cost != cost+a.Cost || (a.Calls == 0) != replay || (a.Cost == 0) != replay {
					t.Fatalf("wrong attempt %+v", a)
				}
				current := callSnapshot(t, e)
				y, _ := bootCallSnapshot(t, e, current)
				if y.find(task.ID).Status != outcome || y.step(t.Context()) {
					t.Fatal("resolved PR ran again")
				}
				// Power loss after the conflict, before the read-only conclusion
				// was durable. The frozen ready journal must survive the reboot.
				x, _ := bootCallSnapshot(t, e, crash)
				f.read = nil
				x.forge, x.models = f, f
				if x.find(task.ID).Status == "failed" {
					if err := x.Action(task.ID, "retry"); err != nil {
						t.Fatal(err)
					}
				}
				if !x.step(t.Context()) || x.find(task.ID).Status != outcome || x.db.Spent != task.Cost ||
					f.requests != 2 || f.lookups != 2 || len(x.db.Pending)+len(x.db.Proofs) != 0 {
					t.Fatal("lost or regenerated correction on restart")
				}
				callSnapshot(t, x)
			})
		}
	}
}

func TestUnsentCorrectionPreservesJournal(t *testing.T) {
	for _, mode := range []string{"open", "unknown", "head", "branch", "base", "missing-base", "zero-base", "signals", "repo-id", "pr-id", "read-error",
		"cancelled", "disabled", "storage", "ref", "patch", "network"} {
		t.Run(mode, func(t *testing.T) {
			e, f, task := correctionConflict(t, true)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stage, reads := "ready", 1
			switch mode {
			case "open", "unknown":
				f.status.State = mode
			case "head":
				f.status.HeadSHA = strings.Repeat("c", 40)
			case "branch":
				f.status.HeadRef += "-other"
			case "base":
				f.status.BaseRef = "develop"
			case "missing-base":
				f.status.BaseSHA = ""
			case "zero-base":
				f.status.BaseSHA = strings.Repeat("0", 40)
			case "signals":
				f.status.Failed = true
			case "repo-id":
				f.status.RepoID++
			case "pr-id":
				f.status.PRID++
			case "read-error":
				f.err = errors.New("private response")
			case "cancelled":
				f.read = cancel
			case "disabled":
				f.read = func() { applyPolicy(t, e, `{"disabled_repos":["demo/checkout"]}`) }
			case "storage":
				f.read = func() { e.path = filepath.Join(t.TempDir(), "missing", "live.json") }
			case "ref", "patch", "network":
				reads = 0
				f.publish = func(p forge.Publication, q forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
					if mode == "network" {
						return forge.Pull{}, errors.New("transport lost")
					}
					ref, sent := publicationStages(p)
					if err := save(ref); err != nil {
						t.Fatal(err)
					}
					if mode == "patch" {
						if err := save(sent); err != nil {
							t.Fatal(err)
						}
					}
					stage = mode
					return forge.Pull{}, forge.ErrPublicationConflict
				}
			}
			before, cost := task.JournalDigest, task.Cost
			if !e.step(ctx) || f.lookups != reads || task.Status != "failed" && task.Status != "queued" ||
				e.db.Proofs[task.ID].Stage != stage || digest(e.db.Pending[task.ID]) != before || task.JournalDigest != before ||
				task.Cost != cost || strings.Contains(task.Error, "private response") || !slices.Equal(task.PathInfo.Published, []string{"src/y"}) {
				t.Fatalf("retired an unverified correction %+v", task)
			}
			if mode == "storage" {
				if e.fault == nil || !e.db.Paused || e.validateState() != nil {
					t.Fatal("storage failure not isolated")
				}
			} else {
				callSnapshot(t, e)
			}
		})
	}
}

func TestUnsentCorrectionReleasesOverlappingApproval(t *testing.T) {
	e, f, a := correctionConflict(t, true)
	if err := e.Action(a.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(a.Repo, "follow-up request", ""); err != nil {
		t.Fatal(err)
	}
	b := e.db.Tasks[0]
	e.models = alternateWriter{f.recorder, "src/new.go", "different change"}
	if !e.step(t.Context()) || b.Status != "awaiting_approval" {
		t.Fatal("cannot prepare follow-up proposal", b.Status, b.Error)
	}
	view := readTestOverlap(t, e, b)
	if view == nil || !view.Blocked || len(view.Items) != 1 || view.Items[0].Kind != "publishing" ||
		!errors.Is(e.Decide(b.ID, b.ApprovalID, "approve", ""), errOverlapBlocked) {
		t.Fatal("pending correction lost precedence", view)
	}
	if err := e.Action(a.ID, "resume"); err != nil || !e.step(t.Context()) || a.Status != "merged" || f.lookups != 1 ||
		readTestOverlap(t, e, b) != nil || e.Decide(b.ID, b.ApprovalID, "approve", "") != nil {
		t.Fatal("verified unsent correction blocked the remaining task", err, a.Status)
	}
	callSnapshot(t, e)
}
