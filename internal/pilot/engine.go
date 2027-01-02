package pilot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/observability"
)

func (e *Engine) Run(ctx context.Context) {
	var wg sync.WaitGroup
	spawn := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	e.mu.Lock()
	probeConfigured := e.runnerProbe != nil
	e.mu.Unlock()
	if probeConfigured {
		spawn(func() {
			for ctx.Err() == nil {
				e.checkRunner(ctx)
				if !sleep(ctx, 10*time.Second) {
					return
				}
			}
		})
	}
	spawn(func() { e.schedule(ctx, true) })
	spawn(func() { e.runSchedules(ctx) })
	if e.defaults.Mode == "live" {
		spawn(func() { e.schedule(ctx, false) })
		if e.webhookEnabled {
			spawn(func() { e.runWebhooks(ctx) })
		}
	}
	// Create a worker only after claiming a job. claim enforces the current
	// online concurrency cap, including when the cap decreases during a run.
	done := make(chan struct{}, 1)
	for ctx.Err() == nil {
		sub, job, ok := e.claim(ctx)
		if ok {
			spawn(func() {
				e.work(ctx, sub, job)
				select {
				case done <- struct{}{}:
				default:
				}
			})
			continue
		}
		select {
		case <-ctx.Done():
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
	wg.Wait()
}

func (e *Engine) schedule(ctx context.Context, scan bool) {
	for ctx.Err() == nil {
		e.mu.Lock()
		minutes, changed := e.cfg.PollEvery, e.changed
		if scan {
			minutes = e.cfg.ScanEvery
		}
		e.mu.Unlock()
		var trigger <-chan time.Time
		if minutes > 0 {
			trigger = time.After(time.Duration(minutes) * time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
			continue
		case <-trigger:
		}
		if e.paused() {
			continue
		}
		if !scan {
			e.poll(ctx)
			continue
		}
		_, err := e.automaticScan(ctx, "", "", nil)
		if err != nil {
			observability.Record(observability.ScanFailed)
		}
	}
}
func (e *Engine) paused() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.db.Paused || e.fault != nil
}
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// A proposed patch belongs to an already active task. Exclude the caller
// here, unlike the queue scan which only considers inactive candidates.
func (e *Engine) busy(t *Task, files []string) bool {
	if len(files) == 0 {
		return false
	}
	for id := range e.active {
		p := e.find(id)
		if p.ID == t.ID || !strings.EqualFold(p.Repo, t.Repo) {
			continue
		}
		for _, path := range files {
			if slices.ContainsFunc(p.Files, func(name string) bool { return path == name || treeConflict(path, name) }) {
				return true
			}
		}
	}
	return false
}

// Per repository, true means an active file and false a strict ancestor
// only. Siblings may share ancestors. Paths are case sensitive, repos are not.
type busyFiles map[string]map[string]bool

func (b busyFiles) forRepo(repo string) map[string]bool {
	if paths := b[repo]; paths != nil {
		return paths
	}
	for name, paths := range b {
		if strings.EqualFold(repo, name) {
			return paths
		}
	}
	return nil
}

func (b busyFiles) add(t *Task) {
	paths := b.forRepo(t.Repo)
	if paths == nil {
		paths = make(map[string]bool)
		b[t.Repo] = paths
	}
	for _, path := range t.Files {
		paths[path] = true
		for i := strings.LastIndexByte(path, '/'); i >= 0; i = strings.LastIndexByte(path, '/') {
			path = path[:i]
			if _, seen := paths[path]; seen {
				break // the rest of this prefix was already indexed
			}
			paths[path] = false
		}
	}
}

func (b busyFiles) conflicts(t *Task) bool {
	if len(b) == 0 || len(t.Files) == 0 {
		return false
	}
	paths := b.forRepo(t.Repo)
	if paths == nil {
		return false
	}
	for _, path := range t.Files {
		if _, found := paths[path]; found {
			return true // exact match or a directory containing an active file
		}
		for i := strings.LastIndexByte(path, '/'); i >= 0; i = strings.LastIndexByte(path, '/') {
			path = path[:i]
			if paths[path] {
				return true // active file above this path
			}
		}
	}
	return false
}

// Optional, non-blocking client state. Do not turn a cooldown into API probes.
func (e *Engine) githubLimit() error {
	if gh, ok := e.forge.(interface{ RateLimit() error }); ok {
		return gh.RateLimit()
	}
	return nil
}

// Preserve only the deadline, never an adapter's diagnostic text.
func githubRetryAt(err error) time.Time {
	var limit *forge.RateLimitError
	if errors.As(err, &limit) && !limit.RetryAt.IsZero() {
		return limit.RetryAt
	}
	if errors.Is(err, forge.ErrRateLimited) {
		return now().Add(time.Minute)
	}
	return time.Time{}
}

func (e *Engine) claim(ctx context.Context) (context.Context, Task, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	if ctx.Err() != nil || e.schedulerGate() != "" || e.githubLimit() != nil {
		return nil, Task{}, false
	}
	busy := busyFiles{}
	e.repoLoad = e.repoLoadWithFiles(busy)
	var estimates routeEstimates
	checked := goalVisibility{}
	blocks := map[roleDispatch]string{}
	for i := len(e.db.Tasks) - 1; i >= 0; i-- {
		t := e.db.Tasks[i]
		if t.Status != "queued" || e.taskGate(t, busy, checked, now()) != "" {
			continue
		}
		if e.newPRLimitReached(t) {
			continue
		}
		if estimates.prices == nil {
			estimates = e.cfg.routeEstimates()
		}
		_, replay := e.db.Pending[t.ID]
		source := t.ReviewSource
		choice := estimates.forTask(t, replay)
		var draft reviewCandidate
		if source != 0 {
			draft = e.db.ReviewCandidates[t.ID]
			if replay || !e.reviewReady(t, draft) || draft.AuthorizedRevision != estimates.reviewRevision(e.revision(), t, choice) {
				e.invalidateReview(t, draft)
			} else if reason, _ := e.cfg.reviewBlock(t, draft, choice); reason != "" {
				e.stopQueuedReview(t, draft, reason)
			}
			if t.Status == "failed" {
				if e.save() != nil {
					return nil, Task{}, false
				}
				continue
			}
		}
		if choice.Blocked {
			// Stay queued with a visible estimate. Do not consume a worker,
			// role reservation or attempt before settings permit execution.
			continue
		}
		amount := choice.AttemptUSD
		if e.spendGate(e.repoLoad, t, amount) != "" {
			continue
		}
		key := t.roleDispatch(choice.Route)
		// A journal replay uses no model budget even on a blocked route.
		if amount > 0 && blocks[key] != "" {
			continue
		}
		cfg, err := e.cfg.withModelRoute(choice.Route).withRepoPolicy(e.cfg.effectivePolicy(t.Repo))
		if err != nil {
			delete(e.db.ReviewCandidates, t.ID)
			t.fail("仓库策略无法解析，请检查角色指令和模板")
			if e.save() != nil {
				return nil, Task{}, false
			}
			continue
		}
		if amount > 0 {
			if ok, slot := e.reserveRoles(t, cfg); !ok {
				if slot != "" {
					blocks[key] = slot
				}
				continue
			}
		}
		sub, stop := context.WithTimeout(ctx, time.Duration(e.cfg.Timeout)*time.Minute)
		e.active[t.ID] = stop
		t.reservation = amount
		e.setReservation(t.ID, amount)
		t.Attempt++
		t.Error = ""
		message := fmt.Sprintf("第 %d 次执行 · 获取 %s 快照", t.Attempt, t.Base)
		if choice.Route != 0 {
			message += fmt.Sprintf(" · 模型路由 #%d", choice.Route)
		} else if choice.MatchedRoute != 0 {
			message += fmt.Sprintf(" · 模型路由 #%d 未通过预算检查，使用默认角色配置", choice.MatchedRoute)
		}
		manualRepair := t.ManualRepair
		if source != 0 {
			message += fmt.Sprintf(" · 复测并重审第 %d 轮补丁", source)
			delete(e.db.ReviewCandidates, t.ID)
		}
		t.move("running", message)
		e.beginAttempt(t)
		if source != 0 {
			e.openAttempt(t.ID).ReviewSource = source
		}
		if e.save() != nil {
			stop()
			delete(e.active, t.ID)
			e.releaseRoles(t.ID)
			t.reservation = 0
			return nil, Task{}, false
		}
		job := *t
		if cfg.Mode == "live" && t.Source == "issue" {
			job.issueCheck = &issueObservation{}
		}
		if source != 0 {
			// Only the admitted job needs a draft that outlives this scan.
			accepted := draft
			job.reviewDraft = &accepted
		}
		if !replay && source == 0 {
			_, job.goalPaths = e.goalContextLocked(t)
		}
		job.binding = e.db.Bindings[t.ID]
		job.ManualRepair = manualRepair
		job.dispatch = &cfg
		job.routeCap = choice.MaxAttemptUSD
		return sub, job, true
	}
	return nil, Task{}, false
}

type result struct {
	review          *reviewCandidate
	reviewWait      bool
	preservePhase   bool
	completedCheck  bool
	unsent          *unsentCorrection
	observed        string
	repetition      repeatState
	obsoleteJournal bool
	pr              forge.Pull
	permanent       bool
	approvalFinal   bool
}

func (e *Engine) step(ctx context.Context) bool {
	sub, t, ok := e.claim(ctx)
	if !ok {
		return false
	}
	e.work(ctx, sub, t)
	return true
}

func terminalModelFailure(err error) bool {
	return errors.Is(err, agent.ErrInvalidReview) || errors.Is(err, agent.ErrSDKBindingMismatch) ||
		errors.Is(err, agent.ErrSDKRejected) || errors.Is(err, agent.ErrSDKRunFailed)
}

func (e *Engine) work(ctx, sub context.Context, t Task) {
	var res result
	err := e.execute(sub, t, &res)
	bindingStop := errors.Is(err, agent.ErrSDKBindingMismatch) || errors.Is(err, errSDKCatalog) || errors.Is(err, errSDKLimit)
	modelStop := terminalModelFailure(err) || bindingStop
	// Service failures supply no new patch instructions. Phase selection
	// and the eligibility of a patch for a one-shot review are independent.
	preservePhase := errors.Is(err, agent.ErrSDKUnavailable) || res.preservePhase
	if modelStop {
		// Permanent rejections and billed failures require operator attention.
		// Replaying the whole task could charge earlier roles twice.
		res.permanent = true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	// Capture the worker deadline before releasing our own context.
	resolve := res.unsent != nil && sub.Err() == nil
	limitedReview := err == errReviewSnapshotLimit && sub.Err() == nil
	e.active[t.ID]()
	delete(e.active, t.ID)
	e.releaseRoles(t.ID)
	current := e.find(t.ID)
	current.reservation = 0
	if res.approvalFinal {
		// The approval, its payload and its completed attempt were saved as a
		// unit. Only the in-memory worker and budget holds changed here.
		e.invalidateView()
		return
	}
	// All parallel roles have now returned. Settle only this task's remaining
	// intents, even if the worker's context was cancelled during the request.
	if len(e.db.Inflight) > 0 {
		prefix := ""
		if errors.Is(err, errAdapterPanic) {
			prefix = adapterPanicPrefix
		} else if errors.Is(err, errModelReplyLost) {
			prefix = lostResponsePrefix
		}
		if prefix != "" && e.settleInterruptedCalls(current, prefix) {
			e.save()
			return
		}
	}
	if resolve && e.finishUnsentCorrection(t, current, *res.unsent) {
		return
	}
	var blocked *issuePublicationStop
	if errors.As(err, &blocked) {
		if e.withdrawIssueApproval(t, current, blocked) {
			return
		}
		// An unexpected journal or a failed save cannot authorize a retry.
		res.permanent = true
	}
	interrupted := false
	// Clear invalidated patches only while moving out of publishing. A save
	// between the remote reply and this lock must retain a replayable journal.
	if res.obsoleteJournal {
		delete(e.db.Pending, t.ID)
		delete(e.db.Proofs, t.ID)
		current.JournalDigest = ""
	}
	retryAt := githubRetryAt(err)
	attempt := e.openAttempt(t.ID)
	// Roll back only an unpaid preflight. For a journal replay the only
	// exception is losing the last slot before entering publishing.
	unpaid := !res.permanent && current.Status == "running" && attempt != nil &&
		attempt.Calls == 0 && current.Cost == t.Cost
	waitForPR := err == errNewPRLimit && unpaid && ctx.Err() == nil && e.unsentNewPR(t, current, attempt)
	deferred := waitForPR || unpaid && !attempt.Replay && !retryAt.IsZero()
	issueStop := issueStopReason(err, attempt)
	if issueStop != nil {
		err, res.permanent, deferred = issueStop, true, false
	}
	// A shutdown cannot undo a permanent stop or discard an already
	// completed test or review failure. Operator cancellation still wins.
	stopping := !res.permanent && !res.completedCheck && ctx.Err() != nil
	if err != nil && !deferred && !res.permanent && current.Status != "cancelled" && !stopping {
		if stop := current.observeFailure(res.repetition, t.dispatch.Workflow.repeatLimit(), err); stop != nil {
			err, res.permanent = stop, true
		}
	}
	// Transfer the entire ordered wave, including mixed failures, only
	// for a real rejection. Diagnostics and attempt logs keep their caps.
	var refusal *reviewRefusal
	var feedback string
	if !stopping && current.Status != "cancelled" && errors.As(err, &refusal) {
		// An untransferable new verdict supersedes the previous wave.
		// Never present stale feedback as the reason for the new stop.
		current.Feedback = ""
		msg := err.Error()
		switch {
		case len(msg) > agent.MaxFeedbackBytes:
			err, res.permanent = feedbackOverflow{}, true
		case publicText(msg) == privateText || e.containsModelCredential(msg):
			err, res.permanent = errors.New("审查反馈包含受限内容，已停止自动返修，请核对审查意见"), true
		default:
			feedback = msg
		}
	}
	_, contextStop := err.(reviewContextFailure)
	switch {
	case current.Status == "cancelled":
	case issueStop != nil:
		e.stopIssue(current, issueStop)
	case bindingStop && t.reviewDraft != nil && e.returnLimitedReview(t, current, attempt):
		current.ReviewStop = reviewService
		current.fail(err.Error() + "。未开始复测或生成，已保留原补丁，请重新确认费用")
	case limitedReview && e.returnLimitedReview(t, current, attempt):
		// The worker was still live at settlement. Shutdown after release
		// cannot invalidate the observed preflight limit or renew consent.
		current.fail("GitHub 限流，本轮尚未复测或调用模型。已保留原补丁，请重新确认复测与审查费用")
	case res.review != nil && (contextStop || modelStop || res.reviewWait || current.Attempt >= current.Max || t.dispatch.Workflow != nil && bool(t.dispatch.Workflow.PauseReviewFailure)):
		// A storage or policy limit must never turn a manual stop into a
		// new paid coding attempt, even when the patch cannot be retained.
		reason := "独立审查服务暂不可用"
		current.ReviewStop = reviewService
		if contextStop {
			reason = "审查阶段：输入超过模型上下文上限，未调用审查模型"
		} else if bindingStop {
			reason = agent.ErrSDKBindingMismatch.Error()
		} else if errors.Is(err, agent.ErrSDKRejected) {
			reason = agent.ErrSDKRejected.Error()
		} else if res.reviewWait {
			current.ReviewStop = reviewCapacity
			reason = "独立审查等待模型并发名额超时"
		}
		if !e.retainReview(current, res.review) {
			current.fail(reason + "，未能保留补丁。请人工核对后决定是否从头重试")
		} else if contextStop {
			current.fail(reason + "。已保留通过测试的补丁，请核对重审条件和费用")
		} else {
			current.fail(reason + "，已保留通过测试的补丁。可确认费用后重新测试并审查")
		}
	case contextStop || refusal == nil && (modelStop || preservePhase && !stopping && (res.permanent || current.Attempt >= current.Max)):
		// Local input limits and model diagnostics are not patch
		// feedback. Even an existing PR with no candidate must keep
		// its original repair instructions on an explicit retry.
		current.ReviewStop = reviewService
		current.fail(err.Error())
	case res.reviewWait:
		// An existing PR or a mixed failure cannot retain this patch.
		current.ReviewStop = reviewCapacity
		current.fail(err.Error())
	case t.reviewDraft != nil && err != nil:
		interrupted = stopping
		current.fail(err.Error())
	case res.observed != "" && err == nil:
		e.finishRepairObservation(current, res.observed)
	case err == nil:
		delete(e.db.Pending, t.ID)
		delete(e.db.Proofs, t.ID)
		current.JournalDigest = ""
		current.Number = res.pr.Number
		current.PR = res.pr.URL
		current.Head = res.pr.HeadSHA
		if e.db.Mode == "live" {
			e.db.Bindings[t.ID] = PullIdentity{res.pr.RepoID, res.pr.PRID}
		}
		if current.Number > 0 {
			current.PathInfo.Published = slices.Clone(current.Files)
		}
		current.Feedback = ""
		current.Error = ""
		if e.cfg.Mode == "demo" {
			current.move("pr_open", "演示草稿已就绪，未写入 GitHub")
		} else if res.pr.Terminal == "merged" {
			current.move("merged", fmt.Sprintf("已核对 PR #%d · 已合并", current.Number))
		} else if res.pr.Terminal == "closed" {
			current.move("closed", fmt.Sprintf("已核对 PR #%d · 已关闭", current.Number))
		} else {
			current.move("pr_open", fmt.Sprintf("已发布草稿 PR #%d · 等待审查", current.Number))
		}
	case errors.Is(err, errRouteCap) || errors.Is(err, errRepairPolicy) || errors.Is(err, errUnexplainedCI) || errors.Is(err, errBusyPatch):
		// A concurrent shutdown must not turn a policy stop into a retry.
		current.fail(err.Error())
	case deferred:
		current.Attempt--
		current.ManualRepair = t.ManualRepair
		current.Next = retryAt
		if waitForPR {
			// claim checks quota on each scan, including after a limit increase.
			current.move("queued", "今日新 PR 额度已用完，保留原补丁和发布授权，额度可用后自动重试")
		} else {
			current.move("queued", "GitHub API 限流，已延后预检，未调用模型")
		}
	case stopping && current.Status != "publishing":
		interrupted = true
		// A paid model request consumes its attempt even if graceful shutdown
		// interrupts a later stage. A small charge may round away in the
		// lifetime total, so also check this dispatch's own receipts.
		if current.Cost == t.Cost && (attempt == nil || attempt.Cost == 0) {
			current.Attempt--
		}
		if current.Attempt >= current.Max {
			current.fail("服务停止，本轮已计费且达到重试上限")
		} else {
			current.move("queued", "服务停止，等待下次启动")
		}
	case res.permanent || current.Attempt >= current.Max:
		current.fail(err.Error())
	default:
		if preservePhase && refusal == nil {
			// Keep first-only reviewers active. No code verdict was issued.
			e.scheduleRetry(current, err.Error())
		} else {
			e.retry(current, err.Error())
		}
		if retryAt.After(current.Next) {
			current.Next = retryAt
		}
	}
	// An independent policy stop or shutdown may have taken precedence.
	// Preserve the phase for a later explicit retry without granting reuse.
	if res.preservePhase && current.Status == "failed" && current.ReviewStop == "" {
		current.ReviewStop = reviewService
	}
	if feedback != "" && (current.Status == "queued" || current.Status == "failed") {
		current.Feedback = feedback
	}
	e.finishAttempt(current, err, interrupted)
	if waitForPR {
		attempt.Failure = "等待新 PR 额度"
	} else if err == errReviewSnapshotLimit && attempt != nil && attempt.Status == "failed" {
		attempt.Failure = "重审前 GitHub 限流"
	}
	e.save()
}
func (e *Engine) retry(t *Task, msg string) {
	if !t.retryingReview() {
		t.Feedback = clip(msg, 3000)
	}
	e.scheduleRetry(t, msg)
}

func (e *Engine) scheduleRetry(t *Task, msg string) {
	t.Next = now().Add(e.cfg.Workflow.delay(t.Attempt))
	t.move("queued", "安排重试 · "+t.Repetition.progress()+msg)
}
func (e *Engine) stage(ctx context.Context, id, status, msg string, p *agent.Proposal, diff string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stageLocked(ctx, id, status, msg, p, diff)
}

func (e *Engine) stageLocked(ctx context.Context, id, status, msg string, p *agent.Proposal, diff string) error {
	e.day()
	t := e.find(id)
	if ctx.Err() != nil || t.Status == "cancelled" {
		return context.Canceled
	}
	if p != nil {
		files := names(p.Changes)
		if e.busy(t, files) {
			if e.db.Mode == "live" {
				return errBusyPatch
			}
			return errors.New("另一个任务正在修改相同文件")
		}
		t.Summary = p.Summary
		if fileScanner(t.Source) && len(t.PathInfo.Origin) == 0 && t.Number == 0 && t.Diff == "" {
			t.PathInfo.Origin = slices.Clone(t.Files)
		}
		if r, ok := e.cfg.repo(t.Repo); ok {
			t.PathInfo.Scope = indexScope(r)
		}
		t.Files = files
		t.Diff = diff
	}
	if status == "publishing" && e.needsNewPRSlot(t) {
		if e.db.PRs >= e.cfg.PRs {
			return errNewPRLimit
		}
		e.db.PRs++
		t.ReservedPR = true
	}
	t.move(status, msg)
	e.stageAttempt(t, status, p != nil)
	return e.save()
}
func (e *Engine) execute(ctx context.Context, t Task, res *result) error {
	cfg := *t.dispatch
	r, ok := cfg.repo(t.Repo)
	if !ok || t.Base != r.Base {
		res.permanent = true
		return errors.New("仓库配置已移除或目标分支已变更")
	}
	if !taskPathsAllowed(r, &t) || namesExcludedPath(r, t.Title) || namesExcludedPath(r, t.Description) {
		res.permanent = true
		return errTaskPathScope
	}
	e.mu.Lock()
	pending, resume := e.db.Pending[t.ID]
	proof := e.db.Proofs[t.ID]
	e.mu.Unlock()
	if resume {
		if pending.Base != r.Base || pending.Repo != t.Repo || pending.Branch != t.Branch || pending.ExpectedHead != t.Head || pending.ExpectedPR != t.Number {
			res.permanent = true
			return errors.New("发布记录与任务不匹配")
		}
		if err := checkDiscoveryPatch(t, pending.Original, pending.Changes); err != nil {
			res.permanent = true
			return err
		}
		diff, changed, err := measurePatch(cfg, r, pending.Original, pending.Changes, t.Diff)
		if err != nil {
			res.permanent = true
			return err
		}
		if diff != t.Diff || t.JournalDigest != digest(pending) {
			res.permanent = true
			return errors.New("待发布补丁与审查记录不匹配，已停止发布")
		}
		// Recheck unsent approvals before reserving today's PR slot. A
		// saved ref may only need a terminal PR read, so defer its Issue
		// request until we know there is a new write to authorize.
		if cfg.Mode == "live" && t.Source == "issue" && proof.Stage == "ready" {
			if err := e.checkIssue(ctx, t); err != nil {
				return stopIssuePublication(proof, err)
			}
		}
		e.mu.Lock()
		err = e.verifyPublicationLimits(t.Repo, len(pending.Changes), changed, res)
		if err == nil {
			err = e.stageLocked(ctx, t.ID, "publishing", "恢复已验证的草稿发布", nil, "")
		}
		e.mu.Unlock()
		if err != nil {
			return err
		}
		if cfg.Mode == "demo" {
			return nil
		}
		return e.publish(ctx, t, pending, res)
	}
	demo := cfg.Mode == "demo"
	wait := func() error {
		if demo && !sleep(ctx, e.delay) {
			return ctx.Err()
		}
		return ctx.Err()
	}
	var snap forge.Snapshot
	var err error
	if demo {
		snap.Files = samples()
	} else {
		snap, err = e.repositorySnapshot(ctx, r)
		if err != nil {
			if t.reviewDraft != nil && errors.Is(err, forge.ErrRateLimited) {
				res.permanent = true
				return errReviewSnapshotLimit
			}
			res.preservePhase = true
			return fmt.Errorf(snapshotFailurePrefix+"%w", err)
		}
	}
	if err = wait(); err != nil {
		return err
	}
	// A catalog lookup can also outlast a repair signal. Preserve the
	// claimed phase and refresh PR state only after both remote reads.
	path := cfg.route(t.Feedback != "")
	if err := e.checkSDKBindings(ctx, t, path); err != nil {
		return err
	}
	if !demo && t.Number > 0 {
		// Fetch the snapshot first: archive retrieval can take many seconds.
		// Never authorize a paid repair using only the pre-backoff signal.
		err = e.recheckRepair(ctx, &t, r, snap.SHA, res)
		if err != nil || res.observed != "" {
			return err
		}
	}
	visible, scopes := modelContext(r, snap.Files)
	if len(visible) == 0 {
		res.permanent = true
		return errors.New("授权范围内没有可用的源文件，请核对仓库路径设置")
	}
	req := agent.Task{Title: t.Title, Description: t.Description, Feedback: t.Feedback, Files: visible, Paths: t.Files, Allowed: scopes}
	if t.Feedback != "" && (changedPathScope(r, &t) || namesExcludedPath(r, t.Feedback) || namesExcludedPath(r, t.Diff)) {
		req.Feedback = "Repository policy changed. Use only the current file excerpts."
	} else if t.Feedback != "" && e.containsModelCredential(t.Feedback) {
		req.Feedback = privateText
	} else {
		req.IncludePreviousAttempt(t.Diff)
	}
	var p agent.Proposal
	if draft := t.reviewDraft; draft != nil {
		if snap.SHA != draft.BaseSHA || !e.reviewDataAllowed(&t, draft.Changes, r) {
			return errors.New("重审基准或授权范围已变化，请从头重试")
		}
		req.Feedback, req.Advice = "", ""
		p = agent.Proposal{Summary: t.Summary, Changes: maps.Clone(draft.Changes)}
	} else {
		req.DependencyPaths = t.currentGoalPaths(visible)
		t.advice = new(adviceHandoff)
		p, err = e.draft(ctx, t, path, &req)
		req.DependencyPaths = nil // independent review uses only the proposed changes
		if err != nil {
			// Keep diagnostics out of the next prompt without hiding
			// actionable edit failures from the repair writer.
			contextLimit := errors.Is(err, agent.ErrTaskContext)
			var budget callBudgetError
			res.preservePhase = !demo && (contextLimit || agent.IsRequestFailure(err) ||
				errors.As(err, &budget) || errors.Is(err, errModelSeatTimeout))
			if contextLimit {
				res.permanent = true
			}
			return fmt.Errorf("生成补丁失败: %w", err)
		}
	}
	if err := checkDiscoveryPatch(t, snap.Files, p.Changes); err != nil {
		return err
	}
	diff, changed, err := measurePatch(cfg, r, snap.Files, p.Changes, "")
	if err != nil {
		return err
	}
	if t.reviewDraft != nil && diff != t.Diff {
		return errors.New("重审补丁与原始变更不一致，请从头重试")
	}
	// A successful archive download can spend the final API request.
	// Validate its base and contents first, before keeping the candidate.
	if t.reviewDraft != nil && errors.Is(e.githubLimit(), forge.ErrRateLimited) {
		res.permanent = true
		return errReviewSnapshotLimit
	}
	if err = e.stage(ctx, t.ID, "testing", "补丁已通过路径与规模检查，开始验证", &p, diff); err != nil {
		return err
	}
	if err = wait(); err != nil {
		return err
	}
	all := maps.Clone(snap.Files)
	maps.Copy(all, p.Changes)
	msg := "沙箱测试通过 · 发起独立审查"
	if demo {
		if err = parseSample(all); err != nil {
			return err
		}
		msg = "示例源码类型检查与测试语法解析通过 · 模拟审查"
	} else {
		check, stop := context.WithTimeout(ctx, time.Duration(cfg.Workflow.effective().TestTimeout)*time.Second)
		out, err := e.test(check, r.Image, r.Command, all)
		timeoutErr := check.Err()
		stop()
		if err == nil && timeoutErr != nil {
			err = timeoutErr
		}
		if err != nil {
			// The sandbox may have reported a command exit just before
			// shutdown. Never infer an exit from a timeout or a signal.
			failed := errors.Is(err, agent.ErrTestFailed) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
			res.completedCheck = timeoutErr == nil || timeoutErr == context.Canceled && failed
			if res.completedCheck && failed {
				res.repetition = repeatedPatch(t, r, snap.SHA, p.Changes, "test", nil)
			}
			return fmt.Errorf("测试失败: %w\n%s", err, clip(out, 1800))
		}
	}
	if err = e.stage(ctx, t.ID, "reviewing", msg, nil, ""); err != nil {
		return err
	}
	if err = wait(); err != nil {
		return err
	}
	verdict, err := e.inspect(ctx, t, path, req, p)
	if err != nil {
		// Waiting for a local slot says nothing about the patch. Retrying
		// the writer would bill it again and skip first-only reviewers.
		// An explicit refusal still supplies genuine repair feedback.
		var refusal *reviewRefusal
		noVerdict := !demo && !errors.As(err, &refusal) && err != errUnpublishedReview
		res.reviewWait = noVerdict && errors.Is(err, errModelSeatTimeout)
		res.preservePhase = noVerdict && !res.reviewWait
		if errors.Is(err, agent.ErrTaskContext) || err == errUnpublishedReview || res.reviewWait {
			res.permanent = true
		}
		// Cancellation during accounting cannot invalidate an explicit
		// refusal or an outage already classified by every failing reviewer.
		rejects, outage := rejectingRoles(err), temporaryReviewFailure(err)
		_, contextStop := err.(reviewContextFailure)
		stopped := ctx.Err()
		res.completedCheck = stopped == nil || stopped == context.Canceled && (len(rejects) > 0 || outage || contextStop)
		if !demo && t.Number == 0 && res.completedCheck && (outage || contextStop) {
			// A one-shot review uses the same changes and original files
			// without writer feedback or planning advice. Save only its size.
			req.Feedback, req.Advice = "", ""
			if n, measureErr := agent.ReviewInputBytes(req, p); measureErr == nil {
				res.review = &reviewCandidate{SourceAttempt: t.Attempt, BaseSHA: snap.SHA, Changes: p.Changes, InputBytes: reviewInputSize(n)}
			}
		}
		if res.completedCheck && len(rejects) > 0 {
			res.repetition = repeatedPatch(t, r, snap.SHA, p.Changes, "review", rejects)
		}
		return err
	}
	// Until a journal exists, automatic recovery would repeat all the
	// completed model calls. Operator cancellation still wins in work.
	beforeJournal := func(err error) error {
		if !demo && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			res.permanent = true
			return errUnpublishedReview
		}
		return err
	}
	// Review may outlast the original authorization. Check before creating
	// a new approval or journal. Later writes use their own checks.
	if err = e.checkIssue(ctx, t); err != nil {
		return beforeJournal(err)
	}
	body := fmt.Sprintf("## Summary\n%s\n\n## Verification\n- Isolated test command passed\n- Independent model review passed\n\nTask %s · %s · attempt %d\n\nPlease review before merging.", p.Summary, t.ID, t.Source, t.Attempt)
	if t.Source == "issue" && t.IssueNumber > 0 {
		body += fmt.Sprintf("\n\nRelated issue: #%d", t.IssueNumber)
	}
	body += cfg.Workflow.suffix()
	pub := forge.Publication{Repo: r.Name, Base: r.Base, BaseSHA: snap.SHA, Branch: t.Branch, Title: clip(strings.ReplaceAll(cfg.Workflow.prefix()+strings.ReplaceAll(t.Title, "\n", " "), "@", "＠"), 200), Body: strings.ReplaceAll(body, "@", "＠"), Changes: p.Changes, Original: map[string]string{}, ExpectedHead: t.Head, ExpectedPR: t.Number, PreparedAt: now()}
	pub.ExpectedRepoID, pub.ExpectedPRID = t.binding.RepoID, t.binding.PRID
	for path := range pub.Changes {
		if original, ok := snap.Files[path]; ok {
			pub.Original[path] = original
		}
	}
	if err = e.preparePublication(ctx, t, verdict, pub, changed, res); err != nil || res.approvalFinal {
		return beforeJournal(err)
	}
	if err = wait(); err != nil {
		return err
	}
	if demo {
		return nil
	}
	return e.publish(ctx, t, pub, res)
}

// Serialize the approval gate with settings changes and the transition to
// publishing. A live write is journaled before it can reach GitHub.
func (e *Engine) preparePublication(ctx context.Context, t Task, verdict string, pub forge.Publication, changed int, res *result) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.issuePolicyLocked(t); err != nil {
		return err
	}
	if err := e.repairPolicyLocked(t); err != nil {
		return err
	}
	e.reviewedAttempt(t.ID, verdict)
	// A successful verdict supersedes prior refusals.
	current := e.find(t.ID)
	current.Repetition = repeatState{}
	if err := e.verifyPublicationLimits(t.Repo, len(pub.Changes), changed, res); err != nil {
		return err
	}
	// A concurrent publication or a lower cap can consume the last slot
	// after claim. Preserve the reviewed patch instead of retrying generation.
	e.day()
	quotaFull := e.db.Mode == "live" && e.newPRLimitReached(current)
	if quotaFull || t.reviewDraft != nil || t.dispatch.Approval || e.cfg.effectivePolicy(t.Repo).Approval ||
		e.publicationOverlapLocked(AccessEntry{}, current, pub) != nil {
		if ctx.Err() != nil || current.Status == "cancelled" {
			return context.Canceled
		}
		// Never persist a successful review while its patch still exists only
		// on the worker's stack. A crash at that point used to rerun coding.
		current.move("reviewing", verdict)
		e.db.Pending[t.ID] = pub
		current.JournalDigest = digest(pub)
		current.ApprovalID = digest([]any{pub, t.Attempt, t.ID, now()})
		message := "检查已通过，等待操作员审阅补丁并批准发布"
		if quotaFull {
			message = "检查通过时今日新 PR 额度已用完，已保留补丁。请人工审批，有可用额度后才能发布"
		}
		current.move("awaiting_approval", message)
		e.finishAttempt(current, nil, false)
		// On a write fault save() halts dispatch. Do not convert a failed
		// checkpoint into a new paid attempt or discard its in-memory data.
		res.approvalFinal = true
		return e.save()
	}
	if e.cfg.Mode == "live" {
		e.db.Pending[t.ID] = pub
		current.JournalDigest = digest(pub)
		e.readyPublication(current)
	}
	if err := e.stageLocked(ctx, t.ID, "publishing", verdict, nil, ""); err != nil {
		delete(e.db.Pending, t.ID)
		delete(e.db.Proofs, t.ID)
		current.JournalDigest = ""
		return err
	}
	return nil
}

func (e *Engine) poll(ctx context.Context) {
	_ = e.SyncPRs(ctx, "")
}

func (e *Engine) SyncPRs(ctx context.Context, id string) error {
	if !e.polling.TryLock() {
		return errors.New("正在同步 PR，请稍后再试")
	}
	defer e.polling.Unlock()
	e.mu.Lock()
	if e.db.needsReview() {
		e.mu.Unlock()
		return ErrRestoreRequired
	}
	cfg := e.cfg
	timeout := time.Duration(cfg.Workflow.effective().PollTimeout) * time.Second
	var list []Task
	var problem error
	checked := goalVisibility{}
	for _, t := range e.db.Tasks {
		if (id == "" || t.ID == id) && t.Number > 0 && !e.disabled(t.Repo) && (t.Status == "pr_open" || e.watchCancelledPR(t, checked)) {
			if _, ok := e.cfg.repo(t.Repo); ok {
				if e.unbound(t) {
					problem = errPRBinding
					continue
				}
				task := *t
				task.binding = e.db.Bindings[t.ID]
				list = append(list, task)
			}
		}
	}
	e.mu.Unlock()
	if id != "" && len(list) == 0 {
		if problem != nil {
			return problem
		}
		return errors.New("任务没有可同步的 PR")
	}
	for _, t := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if retryAt := githubRetryAt(e.githubLimit()); !retryAt.IsZero() {
			return &forge.RateLimitError{RetryAt: retryAt}
		}
		sub, stop := context.WithTimeout(ctx, timeout)
		r, _ := cfg.repo(t.Repo)
		s, err := e.statusForPaths(sub, r, t.Number)
		if err == nil {
			err = sub.Err()
		}
		stop()
		if err != nil {
			observability.Record(observability.SyncFailed)
			if retryAt := githubRetryAt(err); !retryAt.IsZero() {
				return &forge.RateLimitError{RetryAt: retryAt}
			}
			problem = errors.New("无法读取 PR 的最新状态，请核对网络、限流及 Checks 和 Commit statuses 读取权限。私仓建议使用 GitHub App")
			continue
		}
		e.mu.Lock()
		cur := e.find(t.ID)
		if cur != nil && cur.Status == t.Status && cur.Head == t.Head && cur.Number == t.Number &&
			cur.Repo == t.Repo && cur.Branch == t.Branch && cur.Base == t.Base && cur.Updated.Equal(t.Updated) {
			if cfg.Mode == "live" && (e.db.Bindings[t.ID] != t.binding || !t.binding.matches(s)) {
				problem = errPRReplaced
				observability.Record(observability.SyncFailed)
				e.mu.Unlock()
				continue
			}
			if r, ok := e.cfg.repo(t.Repo); !ok || r.Base != t.Base || e.disabled(t.Repo) {
				problem = errors.New("仓库已停用或目标分支已变更，本次同步未写入")
				e.mu.Unlock()
				continue
			}
			if t.Status == "cancelled" {
				// A manual retry, even one cancelled again before our GET
				// finished, supersedes the observation made outside the lock.
				if !e.watchCancelledPR(cur, nil) {
					e.mu.Unlock()
					continue
				}
				if s.HeadSHA != t.Head || s.BaseRef != t.Base || s.HeadRef != t.Branch {
					problem = errors.New("已取消任务的原 PR 或分支已变更，请人工核对")
					e.mu.Unlock()
					continue
				}
				if s.State != "closed" && s.State != "merged" {
					e.mu.Unlock()
					continue
				}
			}
			switch {
			case s.BaseRef != t.Base || s.HeadRef != t.Branch:
				cur.fail("PR 目标分支或来源分支不匹配，已阻止后续任务，请人工核对")
			case s.HeadSHA != t.Head:
				cur.fail("PR 分支被外部修改，已停止自动更新，请人工处理")
			case t.Status == "cancelled":
				message := "已取消返修，原 PR 已关闭"
				if s.State == "merged" {
					message = "已取消返修，原 PR 已合并"
				}
				cur.returnToPublishedPR(s.State, message)
			case s.State == "merged":
				cur.move("merged", "GitHub 已合并")
			case s.State == "closed":
				cur.move("closed", "GitHub 已关闭 PR")
			case s.State == "failed" || s.State == "changes_requested" || s.State == "conflict":
				if e.hideTaskContent(cur, nil) {
					cur.fail(errTaskPathScope.Error())
					break
				}
				if len(cur.PathInfo.Published) == 0 {
					cur.PathInfo.Published = slices.Clone(cur.Files)
				}
				msg := s.State + ": " + s.Feedback
				policy := e.cfg.effectivePolicy(t.Repo)
				if policy.manualUnexplained(s) {
					cur.fail(unexplainedCIReason + " · " + msg)
				} else if policy.manualFeedback(s) {
					cur.fail("工作流设置要求人工处理 · " + msg)
				} else if cur.Attempt >= cur.Max {
					cur.fail(msg)
				} else {
					e.retry(cur, msg)
				}
			default:
				e.mu.Unlock()
				continue
			}
			if err := e.save(); err != nil {
				e.mu.Unlock()
				return err
			}
		}
		e.mu.Unlock()
	}
	return problem
}
