package pilot

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	approvalRejectionPrefix = "人工退回 · "
	approvalFeedbackLimit   = 1000
)

// An approval is tied to a single immutable verification result. Decisions
// never accept patches from the browser, and never publish on the HTTP thread.
func (e *Engine) Decide(id, approvalID, decision, feedback string) error {
	return e.DecideWithOverlap(AdminEntry(), id, approvalID, decision, feedback, OverlapConfirmation{})
}

func (e *Engine) DecideWithOverlap(actor AccessEntry, id, approvalID, decision, feedback string, confirmation OverlapConfirmation) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.db.needsReview() {
		return ErrRestoreRequired
	}
	if e.fault != nil {
		return errors.New("请先修复数据存储")
	}
	t := e.find(id)
	pub, exists := e.db.Pending[id]
	if t == nil || t.Status != "awaiting_approval" || approvalID == "" || approvalID != t.ApprovalID || !exists || e.active[id] != nil {
		return errors.New("审批已处理或补丁已更新，请刷新后审阅")
	}
	actor, valid := e.currentActorLocked(actor)
	if !valid || actor.Role != "admin" && actor.Role != "approver" || !actor.AllowsRepo(t.Repo) {
		return errors.New("审批权限已变化，请重新登录")
	}
	// Rejecting an unsent proposal is safe even when a legacy PR has
	// disappeared or can no longer prove its identity.
	if decision == "approve" && e.unbound(t) {
		return errPRBinding
	}
	if decision == "approve" && e.db.Mode == "live" && !e.db.Bindings[id].admits(pub, e.db.Proofs[id]) {
		return errPRReplaced
	}
	feedback = strings.TrimSpace(feedback)
	if utf8.RuneCountInString(feedback) > approvalFeedbackLimit {
		return errors.New("审批意见不能超过 1000 个字符")
	}
	if decision == "reject" && !goalField(feedback, approvalFeedbackLimit, true) {
		return errors.New("请移除修改意见中的无效字符，允许换行和制表符")
	}
	before := *t
	before.Logs = slices.Clone(t.Logs)
	switch decision {
	case "approve":
		repo, ok := e.cfg.repo(t.Repo)
		if !ok || e.disabled(t.Repo) || repo.Base != pub.Base || t.Base != pub.Base || pub.Repo != t.Repo || pub.ExpectedHead != t.Head || pub.Branch != t.Branch || pub.ExpectedPR != t.Number {
			return errors.New("仓库已停用或任务基准已变更")
		}
		if e.hideTaskContent(t, nil) {
			return errTaskPathScope
		}
		if err := checkDiscoveryPatch(*t, pub.Original, pub.Changes); err != nil {
			return err
		}
		diff, _, err := measurePatch(e.cfg, repo, pub.Original, pub.Changes, t.Diff)
		if err != nil || diff != t.Diff || t.JournalDigest != digest(pub) {
			return errors.New("补丁或限制已变更，请退回重做")
		}
		overlap := e.publicationOverlapLocked(actor, t, pub)
		if err := overlap.confirm(confirmation); err != nil {
			return err
		}
		t.Next = time.Time{}
		t.Max++ // publication has its own dispatch, no additional model pass
		message := "人工已批准，等待发布已审阅的补丁"
		if overlap != nil {
			message = "人工已核对文件重叠并批准，等待发布已审阅的补丁"
		}
		t.move("queued", message)
		e.readyPublication(t)
	case "reject":
		if confirmation.Confirmed || confirmation.Revision != "" {
			return errOverlapChanged
		}
		if feedback == "" {
			return errors.New("退回时请填写修改意见")
		}
		delete(e.db.Pending, id)
		t.JournalDigest = ""
		t.Feedback = feedback
		t.fail(approvalRejectionPrefix + feedback)
	default:
		return errors.New("请选择批准或退回")
	}
	t.ApprovalID = ""
	record := e.markAttemptDecision(id, decision)
	var err error
	if confirmation.Confirmed {
		err = e.saveAccess(e.accessCopy(), actor, "publication.overlap", digest(id)[:24])
	} else {
		err = e.save()
	}
	if err != nil {
		if record != nil {
			record.Decision = ""
		}
		*t = before
		delete(e.db.Proofs, id)
		e.db.Pending[id] = pub
		return errors.New("审批写入失败，调度已暂停")
	}
	return nil
}
