package pilot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

func (e *Engine) Run(ctx context.Context) {
	var wg sync.WaitGroup
	spawn := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	if e.runnerProbe != nil {
		spawn(func() {
			for ctx.Err() == nil {
				e.checkRunner(ctx)
				if !sleep(ctx, 10*time.Second) {
					return
				}
			}
		})
	}
	for i := 0; i < e.cfg.Workers; i++ {
		spawn(func() {
			for ctx.Err() == nil {
				if !e.step(ctx) {
					sleep(ctx, 500*time.Millisecond)
				}
			}
		})
	}
	if e.cfg.ScanEvery > 0 {
		spawn(func() {
			for sleep(ctx, time.Duration(e.cfg.ScanEvery)*time.Minute) {
				if e.paused() {
					continue
				}
				sub, cancel := context.WithTimeout(ctx, 3*time.Minute)
				_, err := e.Scan(sub, "")
				cancel()
				if err != nil {
					log.Printf("scan: %v", err)
				}
			}
		})
	}
	if e.cfg.Mode == "live" {
		spawn(func() {
			for sleep(ctx, time.Duration(e.cfg.PollEvery)*time.Minute) {
				if !e.paused() {
					e.poll(ctx)
				}
			}
		})
	}
	wg.Wait()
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
func (e *Engine) busy(t *Task, files []string) bool {
	if len(files) == 0 {
		return false
	}
	for id := range e.active {
		p := e.find(id)
		if p.ID == t.ID || p.Repo != t.Repo {
			continue
		}
		for _, path := range files {
			if slices.Contains(p.Files, path) {
				return true
			}
		}
	}
	return false
}

// Reserve the estimated maximum for a coding + review pass before dispatch.
// Tokens are ultimately billed using provider-reported usage.
func (c Config) reservation() float64 {
	if c.Mode == "demo" {
		return 0
	}
	return (120000*c.InputPrice + 9728*c.OutputPrice) / 1e6
}
func (e *Engine) claim(ctx context.Context) (context.Context, Task, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	if e.fault != nil || e.runnerDown || e.db.Paused || ctx.Err() != nil || len(e.active) >= e.cfg.Workers {
		return nil, Task{}, false
	}
	for i := len(e.db.Tasks) - 1; i >= 0; i-- {
		t := e.db.Tasks[i]
		if t.Status != "queued" || e.active[t.ID] != nil || t.Next.After(now()) || e.busy(t, t.Files) {
			continue
		}
		if t.Number == 0 && !t.ReservedPR && e.db.PRs >= e.cfg.PRs {
			continue
		}
		amount := e.cfg.reservation()
		if _, replay := e.db.Pending[t.ID]; replay {
			amount = 0
		}
		if amount > 0 && e.db.Spent+e.reserved+amount > e.cfg.Budget {
			continue
		}
		sub, stop := context.WithTimeout(ctx, time.Duration(e.cfg.Timeout)*time.Minute)
		e.active[t.ID] = stop
		e.reserved += amount
		t.reservation = amount
		t.Attempt++
		t.Error = ""
		t.move("running", fmt.Sprintf("第 %d 次执行 · 获取 %s 快照", t.Attempt, t.Base))
		if e.save() != nil {
			stop()
			delete(e.active, t.ID)
			e.reserved -= amount
			return nil, Task{}, false
		}
		return sub, *t, true
	}
	return nil, Task{}, false
}

type result struct {
	cost      float64
	pr        forge.Pull
	permanent bool
}

func (e *Engine) step(ctx context.Context) bool {
	sub, t, ok := e.claim(ctx)
	if !ok {
		return false
	}
	var res result
	err := e.execute(sub, t, &res)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	e.active[t.ID]()
	delete(e.active, t.ID)
	e.reserved = max(0, e.reserved-t.reservation)
	current := e.find(t.ID)
	e.db.Spent += res.cost
	current.Cost += res.cost
	switch {
	case current.Status == "cancelled":
	case err == nil:
		delete(e.db.Pending, t.ID)
		current.Number = res.pr.Number
		current.PR = res.pr.URL
		current.Head = res.pr.HeadSHA
		current.Feedback = ""
		current.Error = ""
		if e.cfg.Mode == "demo" {
			current.move("pr_open", "演示草稿已就绪，未写入 GitHub")
		} else {
			current.move("pr_open", fmt.Sprintf("已发布草稿 PR #%d · 等待审查", current.Number))
		}
	case ctx.Err() != nil && current.Status != "publishing":
		current.Attempt--
		current.move("queued", "服务停止，等待下次启动")
	case res.permanent || current.Attempt >= current.Max:
		current.fail(err.Error())
	default:
		e.retry(current, err.Error())
	}
	e.save()
	return true
}
func (e *Engine) retry(t *Task, msg string) {
	t.Feedback = clip(msg, 3000)
	t.Next = now().Add(time.Second * time.Duration(5<<min(6, t.Attempt-1)))
	t.move("queued", "安排重试 · "+msg)
}
func (e *Engine) stage(ctx context.Context, id, status, msg string, p *agent.Proposal, diff string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	t := e.find(id)
	if ctx.Err() != nil || t.Status == "cancelled" {
		return context.Canceled
	}
	if p != nil {
		files := names(p.Changes)
		if e.busy(t, files) {
			return errors.New("另一个任务正在修改相同文件")
		}
		t.Summary = p.Summary
		t.Files = files
		t.Diff = diff
	}
	if status == "publishing" && t.Number == 0 && !t.ReservedPR {
		if e.db.PRs >= e.cfg.PRs {
			return errors.New("今日新 PR 额度已用完")
		}
		e.db.PRs++
		t.ReservedPR = true
	}
	t.move(status, msg)
	return e.save()
}
func (e *Engine) execute(ctx context.Context, t Task, res *result) error {
	r, ok := e.cfg.repo(t.Repo)
	if !ok || t.Base != r.Base {
		res.permanent = true
		return errors.New("仓库配置已移除或目标分支已变更")
	}
	e.mu.Lock()
	pending, resume := e.db.Pending[t.ID]
	e.mu.Unlock()
	if resume {
		if pending.Base != r.Base || pending.Repo != t.Repo || pending.Branch != t.Branch || pending.ExpectedHead != t.Head {
			res.permanent = true
			return errors.New("发布记录与任务不匹配")
		}
		if _, err := checkPatch(e.cfg, r, pending.Original, pending.Changes); err != nil {
			res.permanent = true
			return err
		}
		if err := e.stage(ctx, t.ID, "publishing", "恢复已验证的草稿发布", nil, ""); err != nil {
			return err
		}
		return e.publish(ctx, t.ID, pending, res)
	}
	demo := e.cfg.Mode == "demo"
	wait := func() error {
		if demo && !sleep(ctx, e.delay) {
			return ctx.Err()
		}
		return ctx.Err()
	}
	charge := func(u agent.Usage) {
		res.cost += (float64(max(u.Input, 0))*e.cfg.InputPrice + float64(max(u.Output, 0))*e.cfg.OutputPrice) / 1e6
	}
	var snap forge.Snapshot
	var err error
	if demo {
		snap.Files = samples()
	} else {
		snap, err = e.forge.Snapshot(ctx, r.Name, r.Base)
		if err != nil {
			return fmt.Errorf("获取仓库失败: %w", err)
		}
	}
	if err = wait(); err != nil {
		return err
	}
	feedback := t.Feedback
	if feedback != "" && t.Diff != "" {
		feedback += "\nPrevious attempt (regenerate full solution against current base):\n" + clip(t.Diff, 4500)
	}
	req := agent.Task{Title: t.Title, Description: t.Description, Feedback: feedback, Files: snap.Files, Paths: t.Files, Allowed: r.Paths}
	var p agent.Proposal
	if demo {
		p = example(t.Source)
	} else {
		p, err = e.models.Propose(ctx, req)
		charge(p.Usage)
		if err != nil {
			return fmt.Errorf("生成补丁失败: %w", err)
		}
	}
	diff, err := checkPatch(e.cfg, r, snap.Files, p.Changes)
	if err != nil {
		return err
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
		out, err := e.test(ctx, r.Image, r.Command, all)
		if err != nil {
			return fmt.Errorf("测试失败: %w\n%s", err, clip(out, 1800))
		}
	}
	if err = e.stage(ctx, t.ID, "reviewing", msg, nil, ""); err != nil {
		return err
	}
	if err = wait(); err != nil {
		return err
	}
	verdict := "演示审查通过"
	if !demo {
		rev, err := e.models.Review(ctx, req, p)
		charge(rev.Usage)
		if err != nil {
			return fmt.Errorf("审查失败: %w", err)
		}
		if !rev.Approved {
			return errors.New("审查要求修改: " + rev.Feedback)
		}
		verdict = "独立审查通过 · " + rev.Feedback
	}
	if err = e.stage(ctx, t.ID, "publishing", verdict, nil, ""); err != nil {
		return err
	}
	if err = wait(); err != nil {
		return err
	}
	if demo {
		return nil
	}
	body := fmt.Sprintf("## Summary\n%s\n\n## Verification\n- Isolated test command passed\n- Independent model review passed\n\nTask %s · %s · attempt %d\n\nPlease review before merging.", p.Summary, t.ID, t.Source, t.Attempt)
	pub := forge.Publication{Repo: r.Name, Base: r.Base, BaseSHA: snap.SHA, Branch: t.Branch, Title: clip(strings.ReplaceAll(t.Title, "\n", " "), 200), Body: strings.ReplaceAll(body, "@", "＠"), Changes: p.Changes, Original: map[string]string{}, ExpectedHead: t.Head}
	for path := range pub.Changes {
		if original, ok := snap.Files[path]; ok {
			pub.Original[path] = original
		}
	}
	// Journal the exact verified payload before attempting an external write.
	e.mu.Lock()
	e.db.Pending[t.ID] = pub
	err = e.save()
	e.mu.Unlock()
	if err != nil {
		return err
	}
	return e.publish(ctx, t.ID, pub, res)
}

func (e *Engine) publish(ctx context.Context, id string, pub forge.Publication, res *result) error {
	var err error
	res.pr, err = e.forge.Publish(ctx, pub)
	if errors.Is(err, forge.ErrBaseChanged) {
		e.mu.Lock()
		delete(e.db.Pending, id)
		e.mu.Unlock()
	}
	if err != nil {
		return fmt.Errorf("发布失败: %w", err)
	}
	return nil
}

func (e *Engine) poll(ctx context.Context) {
	e.mu.Lock()
	var list []Task
	for _, t := range e.db.Tasks {
		if t.Status == "pr_open" && t.Number > 0 {
			if _, ok := e.cfg.repo(t.Repo); ok {
				list = append(list, *t)
			}
		}
	}
	e.mu.Unlock()
	for _, t := range list {
		if ctx.Err() != nil {
			return
		}
		sub, stop := context.WithTimeout(ctx, 45*time.Second)
		s, err := e.forge.Status(sub, t.Repo, t.Number)
		stop()
		if err != nil {
			log.Printf("check %s PR #%d: %v", t.Repo, t.Number, err)
			continue
		}
		e.mu.Lock()
		cur := e.find(t.ID)
		if cur.Status == "pr_open" && cur.Head == t.Head {
			switch {
			case s.State == "merged":
				cur.move("merged", "GitHub 已合并")
			case s.State == "closed":
				cur.move("closed", "GitHub 已关闭 PR")
			case s.HeadSHA != t.Head:
				cur.fail("PR 分支被外部修改，已停止自动更新，请人工处理")
			case s.State == "failed" || s.State == "changes_requested" || s.State == "conflict":
				msg := s.State + ": " + s.Feedback
				if cur.Attempt >= cur.Max {
					cur.fail(msg)
				} else {
					e.retry(cur, msg)
				}
			default:
				e.mu.Unlock()
				continue
			}
			e.save()
		}
		e.mu.Unlock()
	}
}
