package pilot

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

var (
	legacyHead  = regexp.MustCompile("^[0-9a-f]{40}$")
	errLegacyPR = errors.New("任务信息不完整、不可用或身份已确认，请刷新后检查")
	errStalePR  = errors.New("原任务、配置或远端记录已变化，请重新核对")
)

type IdentityPreview struct {
	Repo   string `json:"repo"`
	Number int    `json:"pr_number"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Head   string `json:"head"`
	State  string `json:"state"`
	// Browser numbers cannot represent every GitHub database ID.
	RepoID   int64  `json:"repo_id,string"`
	PRID     int64  `json:"pr_id,string"`
	Revision string `json:"revision"`
}

type IdentityConfirmation struct {
	Revision  string `json:"revision"`
	Confirmed bool   `json:"confirmed"`
}

func validPullSHA(value string) bool {
	return legacyHead.MatchString(value) && value != strings.Repeat("0", 40)
}

func (e *Engine) identityStage(t *Task) string {
	if e.db.Mode != "live" || t.Number <= 0 || t.Head == "" || t.PR == "" {
		return ""
	}
	if e.db.Bindings[t.ID].valid() {
		return "verified"
	}
	if !t.Archived && slices.Contains([]string{"pr_open", "queued", "failed", "cancelled", "awaiting_approval"}, t.Status) &&
		slices.Contains([]string{"", "ready"}, e.db.Proofs[t.ID].Stage) {
		return "legacy"
	}
	return ""
}

func (e *Engine) PreviewPullIdentity(ctx context.Context, id string) (IdentityPreview, error) {
	return e.checkIdentity(ctx, id, nil)
}
func (e *Engine) ConfirmPullIdentity(ctx context.Context, id string, input IdentityConfirmation) error {
	if !input.Confirmed || !accessDigest.MatchString(input.Revision) {
		return errors.New("请先预览数字身份并确认已核对原始发布记录")
	}
	_, err := e.checkIdentity(ctx, id, &input)
	return err
}

// Return the immutable target and its local revision under e.mu. A stale
// read, newly hidden goal, conflicting publication or settings change may
// not bind a new remote identity to a previously verified patch.
func (e *Engine) legacyTargetLocked(id string) (IdentityPreview, Repo, error) {
	if e.db.needsReview() {
		return IdentityPreview{}, Repo{}, ErrRestoreRequired
	}
	t := e.find(id)
	if t == nil || e.fault != nil || e.active[id] != nil || e.identityStage(t) != "legacy" || e.disabled(t.Repo) ||
		!validPullSHA(t.Head) || t.Branch == t.Base ||
		!forge.ValidTarget(t.Repo, t.Branch) || e.hideTaskContent(t, nil) ||
		!strings.EqualFold(t.PR, fmt.Sprintf("https://github.com/%s/pull/%d", t.Repo, t.Number)) {
		return IdentityPreview{}, Repo{}, errLegacyPR
	}
	r, ok := e.cfg.repo(t.Repo)
	if !ok || r.Base != t.Base {
		return IdentityPreview{}, Repo{}, errLegacyPR
	}
	info := IdentityPreview{Repo: t.Repo, Number: t.Number, Branch: t.Branch, Head: t.Head, Base: t.Base}
	info.Revision = digest([]any{e.started, e.revision(), id, t.Status, t.Updated, t.ApprovalID, t.JournalDigest, t.Paused, t.ManualRepair, e.db.Proofs[id]})
	return info, r, nil
}

// The GitHub client validates the pull, refs and terminal evidence without
// loading reviews, comments or CI. Other Forge adapters expose only Status.
func (e *Engine) readPullIdentity(ctx context.Context, r Repo, number int) (forge.Status, error) {
	if reader, ok := e.forge.(interface {
		PullIdentity(context.Context, string, int) (forge.Status, error)
	}); ok {
		return reader.PullIdentity(ctx, r.Name, number)
	}
	return e.statusForPaths(ctx, r, number)
}

func (e *Engine) checkIdentity(ctx context.Context, id string, confirm *IdentityConfirmation) (IdentityPreview, error) {
	e.mu.Lock()
	target, r, err := e.legacyTargetLocked(id)
	timeout := time.Duration(e.cfg.Workflow.effective().PollTimeout) * time.Second
	e.mu.Unlock()
	if err != nil {
		return IdentityPreview{}, err
	}
	sub, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	s, err := e.readPullIdentity(sub, r, target.Number)
	if until := githubRetryAt(err); !until.IsZero() {
		return IdentityPreview{}, &forge.RateLimitError{RetryAt: until}
	}
	if err != nil || sub.Err() != nil {
		return IdentityPreview{}, errors.New("无法核对 GitHub PR，请检查仓库权限和网络")
	}
	if s.HeadSHA != target.Head || s.HeadRef != target.Branch || s.BaseRef != target.Base || s.RepoID <= 0 || s.PRID <= 0 {
		return IdentityPreview{}, errPRReplaced
	}
	info := target
	switch s.State {
	case "merged", "closed":
		info.State = s.State
	case "open", "conflict", "failed", "changes_requested":
		info.State = "open"
	default:
		return IdentityPreview{}, errLegacyPR
	}
	info.RepoID, info.PRID = s.RepoID, s.PRID
	info.Revision = digest([]any{info, s.BaseSHA})
	e.mu.Lock()
	defer e.mu.Unlock()
	current, _, err := e.legacyTargetLocked(id)
	if err != nil {
		return IdentityPreview{}, err
	}
	if current != target || sub.Err() != nil || confirm != nil && info.Revision != confirm.Revision {
		return IdentityPreview{}, errStalePR
	}
	if _, pending := e.db.Pending[id]; pending && info.State != "open" {
		return IdentityPreview{}, errors.New("原 PR 已结束，请先退回未发布的旧补丁，再核对数字身份")
	}
	if confirm == nil {
		return info, nil
	}
	return info, e.bindIdentityLocked(e.find(id), info)
}

func (e *Engine) bindIdentityLocked(t *Task, info IdentityPreview) error {
	id := t.ID
	before := *t
	before.Logs = slices.Clone(t.Logs)
	old, pending := e.db.Pending[id]
	proof, started := e.db.Proofs[id]
	if pending {
		if old.ExpectedPR != t.Number || old.ExpectedHead != t.Head || old.ExpectedRepoID != 0 || old.ExpectedPRID != 0 || digest(old) != t.JournalDigest ||
			started || t.Status != "awaiting_approval" {
			return errInvalidProof
		}
		pub := old
		pub.ExpectedRepoID, pub.ExpectedPRID = info.RepoID, info.PRID
		t.JournalDigest = digest(pub)
		e.db.Pending[id] = pub
		t.ApprovalID = digest([]any{t.ApprovalID, t.JournalDigest, now()})
	}
	e.db.Bindings[id] = PullIdentity{info.RepoID, info.PRID}
	msg := "部署管理员已核对原 PR 的数字身份"
	if info.State == "closed" || info.State == "merged" {
		t.Paused = false
		t.Error, t.Feedback = "", ""
		t.Next = time.Time{}
		t.Status = info.State
		msg += "，已同步远端最终状态"
	} else if t.Status == "queued" {
		t.Paused = true
		t.ManualRepair = false
		msg += "，请核对后单独恢复排队"
	}
	t.move(t.Status, msg)
	if err := e.saveAccess(e.accessCopy(), AdminEntry(), "pr.identity", digest(id)[:24]); err != nil {
		*t = before
		delete(e.db.Bindings, id)
		if pending {
			e.db.Pending[id] = old
		}
		if started {
			e.db.Proofs[id] = proof
		}
		return err
	}
	return nil
}
