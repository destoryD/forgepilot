package pilot

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	maxBulkTasks    = 100
	maxBulkReceipts = 256
)

var (
	bulkKey            = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)
	ErrBulkForbidden   = errors.New("请指定授权范围内的仓库或任务")
	ErrBulkUnavailable = errors.New("批量任务存储不可用，请检查数据卷后使用原幂等键重试")
	ErrBulkFormat      = errors.New("每批 1–100 条，提交须带 16–80 位字母、数字、下划线或短横线组成的幂等键")
)

type BulkTaskItem struct {
	Repo        string   `json:"repo"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Priority    bool     `json:"priority,omitempty"`
	Labels      []string `json:"labels,omitempty"`
}

type BulkTaskRequest struct {
	Items          []BulkTaskItem `json:"items"`
	SkipDuplicates bool           `json:"skip_duplicates,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	PreviewID      string         `json:"preview_id,omitempty"`
}

type BulkTaskRow struct {
	Index       int    `json:"index"`
	Status      string `json:"status"`
	TaskID      string `json:"task_id,omitempty"`
	DuplicateOf int    `json:"duplicate_of,omitempty"`
	Error       string `json:"error,omitempty"`
	TaskEstimate
}

type BulkTaskResult struct {
	Ready     bool          `json:"ready"`
	Remaining int           `json:"remaining"` // before admission
	Creatable int           `json:"creatable"`
	Skipped   int           `json:"skipped"`
	Created   int           `json:"created"`
	Replayed  bool          `json:"replayed"`
	Items     []BulkTaskRow `json:"items"`
	Error     string        `json:"error,omitempty"`
	PreviewID string        `json:"preview_id,omitempty"`
	BatchID   string        `json:"batch_id,omitempty"`
}

type bulkPlan struct {
	result BulkTaskResult
	items  []BulkTaskItem
	keys   []string
	bases  []string
}

// Match Create/enqueue exactly, including the legacy NUL-delimited key.
// Changing labels, urgency, or description does not create a second task.
func bulkManualKey(item BulkTaskItem) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(item.Repo+"\x00manual\x00"+strings.ToLower(item.Title))))
}

// Validate every row before doing any duplicate elimination. A bad label on
// an otherwise duplicate task must still prevent the entire batch.
func (e *Engine) bulkItemError(item BulkTaskItem, labelErr error) string {
	repo, ok := e.cfg.repo(item.Repo)
	switch {
	case !ok || e.disabled(item.Repo):
		return "请选择已启用的仓库"
	case item.Title == "" || !goalField(item.Title, 160, false):
		return "标题须为 1–160 个字符，不能含换行或控制字符"
	case !goalField(item.Description, 4000, true):
		return "描述最多 4000 个字符，不能含异常控制字符"
	case namesExcludedPath(repo, item.Title) || namesExcludedPath(repo, item.Description):
		return "标题或描述引用了仓库排除的路径"
	case labelErr != nil:
		return labelErr.Error()
	}
	return ""
}

// The request is already scoped to the actor. A single scan of the current
// queue follows the same terminal-status exceptions as individual creation.
func (e *Engine) planBulkTasks(items []BulkTaskItem, labelErrors []error, skip bool, day string) bulkPlan {
	p := bulkPlan{items: items, keys: make([]string, len(items)), bases: make([]string, len(items))}
	res := &p.result
	res.Remaining = e.cfg.Daily
	if day == e.db.Day {
		res.Remaining = max(0, res.Remaining-e.db.Today)
	}
	res.Items = make([]BulkTaskRow, len(items))
	first := make(map[string]int, len(items))
	for i, item := range items {
		row := &res.Items[i]
		row.Index = i + 1
		if msg := e.bulkItemError(item, labelErrors[i]); msg != "" {
			row.Status, row.Error = "invalid", msg
			if res.Error == "" {
				res.Error = fmt.Sprintf("第 %d 行无效，%s", i+1, msg)
			}
			continue
		}
		key := bulkManualKey(item)
		p.keys[i] = key
		if n := first[key]; n != 0 {
			row.Status, row.DuplicateOf = "repeated", n
			res.Skipped++
			continue
		}
		first[key] = i + 1
	}
	for _, t := range e.db.Tasks {
		// A cross-source copy cannot become an "existing" manual task
		// in a receipt. Reject the batch without exposing the source ID.
		if n := first[e.cancelledCopyKey(t)]; n != 0 && t.Repo == items[n-1].Repo && e.sameCopyDescription(t, items[n-1].Description) {
			row := &res.Items[n-1]
			if row.Status == "existing" {
				res.Skipped--
			}
			row.Status, row.TaskID, row.Error = "invalid", "", "与保留原 PR 或费用记录的已取消任务内容相同，请在原任务中重试"
			if res.Error == "" {
				res.Error = fmt.Sprintf("第 %d 行无效，%s", n, row.Error)
			}
			continue
		}
		n := first[t.Key]
		if n == 0 || t.Repo != items[n-1].Repo || t.Source != "manual" || !e.holdsTaskKey(t) {
			continue
		}
		row := &res.Items[n-1]
		if row.Status == "" {
			row.Status, row.TaskID = "existing", t.ID
			res.Skipped++
		}
	}
	prices := e.cfg.routeEstimates()
	for i, item := range items {
		row := &res.Items[i]
		switch row.Status {
		case "invalid", "existing":
			continue
		case "repeated":
			row.TaskID = res.Items[row.DuplicateOf-1].TaskID
			continue
		}
		repo, _ := e.cfg.repo(item.Repo)
		p.bases[i] = repo.Base
		row.TaskEstimate = prices.forTask(&Task{Repo: item.Repo, Source: "manual", Title: item.Title, Description: item.Description}, false)
		row.Status = "ready"
		res.Creatable++
	}
	if res.Error == "" {
		switch {
		case res.Skipped > 0 && !skip:
			res.Error = "存在重复任务，请核对后移除重复行或选择跳过重复"
		case res.Creatable == 0:
			res.Error = "所有任务均重复，没有可创建的新任务"
		case res.Creatable > res.Remaining:
			res.Error = "今日剩余任务额度不足，未创建任何任务"
		}
	}
	res.Ready = res.Error == ""
	return p
}

// Re-check a delegated credential under the same lock as the eventual write.
// Scope is checked for the entire batch before looking up receipts or tasks.
func (e *Engine) bulkActor(a AccessEntry, items []BulkTaskItem) (AccessEntry, bool) {
	current, ok := e.currentActorLocked(a)
	if !ok || current.Role != "operator" && current.Role != "admin" {
		return AccessEntry{}, false
	}
	for _, item := range items {
		if !a.AllowsRepo(item.Repo) || !current.AllowsRepo(item.Repo) {
			return AccessEntry{}, false
		}
	}
	return current, true
}

// BulkTasks previews or atomically admits independent manual tasks. A preview
// never reserves capacity. Receipts take precedence over current policy and
// duplicate state, but never over current authorization.
func (e *Engine) BulkTasks(actor AccessEntry, req BulkTaskRequest, preview bool) (BulkTaskResult, error) {
	var empty BulkTaskResult
	if len(req.Items) < 1 || len(req.Items) > maxBulkTasks || (!preview || req.IdempotencyKey != "") && !bulkKey.MatchString(req.IdempotencyKey) {
		return empty, ErrBulkFormat
	}
	items := slices.Clone(req.Items)
	labelErrors := make([]error, len(items))
	for i, item := range items {
		items[i].Repo, items[i].Title = strings.TrimSpace(item.Repo), strings.TrimSpace(item.Title)
		if labels, err := normalizeTaskLabels(item.Labels); err == nil {
			items[i].Labels = labels
		} else {
			labelErrors[i] = err
		}
	}
	body := digest([]any{items, req.SkipDuplicates})
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.bulkActor(actor, items)
	if !ok {
		return empty, ErrBulkForbidden
	}
	if e.fault != nil {
		return empty, ErrBulkUnavailable
	}
	key := digest([]string{"tasks.bulk", a.ID, req.IdempotencyKey})
	if req.IdempotencyKey != "" {
		for _, receipt := range e.db.BulkReceipts {
			if receipt.Key != key {
				continue
			}
			if receipt.Request != body {
				return empty, errors.New("该幂等键已用于不同内容，请核对原提交")
			}
			return e.replayBulk(receipt, items)
		}
	}
	day := now().Format("2006-01-02")
	plan := e.planBulkTasks(items, labelErrors, req.SkipDuplicates, day)
	res := &plan.result
	if preview || req.PreviewID != "" {
		// A preview is advisory and scoped to this server run. A preview
		// made before picking an idempotency key may use any fresh key.
		// Otherwise keep that original key through confirmation.
		fingerprint := digest([]any{"tasks.bulk.preview", a.ID, e.started, day, e.revision(), body, *res})
		bound := digest([]string{fingerprint, key})
		if preview {
			res.PreviewID = fingerprint
			if req.IdempotencyKey != "" {
				res.PreviewID = bound
			}
			return *res, nil
		}
		if fingerprint != req.PreviewID && bound != req.PreviewID {
			return empty, errors.New("任务内容、配置或准入结果已变化，请重新预览")
		}
	}
	if !res.Ready {
		return empty, errors.New(res.Error)
	}
	e.day()
	if e.db.Day != day {
		return empty, errors.New("已跨 UTC 日界，请重新预览")
	}
	return e.commitBulk(a, key, body, plan)
}

func (e *Engine) commitBulk(a AccessEntry, key, body string, p bulkPlan) (BulkTaskResult, error) {
	res := p.result
	ts := now()
	var b [12]byte
	rand.Read(b[:])
	res.BatchID = fmt.Sprintf("%x", b)
	used := make(map[string]bool, len(e.db.Tasks)+res.Creatable)
	for _, t := range e.db.Tasks {
		used[t.ID] = true
	}
	normal := make([]*Task, 0, len(e.db.Tasks)+res.Creatable)
	var urgent []*Task
	for i, item := range p.items {
		row := &res.Items[i]
		switch row.Status {
		case "existing":
			continue
		case "repeated":
			row.TaskID = res.Items[row.DuplicateOf-1].TaskID
			continue
		}
		id := digest([]any{"tasks.bulk", res.BatchID, i})[:16]
		if used[id] {
			return BulkTaskResult{}, errors.New("任务编号冲突，未创建任何任务")
		}
		used[id] = true
		t := &Task{ID: id, Key: p.keys[i], Repo: item.Repo, Base: p.bases[i], Source: "manual",
			Title: item.Title, Description: item.Description, Labels: item.Labels, Prioritized: item.Priority,
			Max: e.cfg.Retries + 1, Created: ts, Branch: e.cfg.Workflow.branch(id)}
		t.move("queued", fmt.Sprintf("批量创建 · 第 %d 项已加入队列", i+1))
		if item.Priority {
			urgent = append(urgent, t)
		} else {
			normal = append(normal, t)
		}
		row.TaskID, row.Status = id, "created"
		res.Created++
	}
	// claim consumes from the tail. Preserve submitted order within each
	// priority and the relative order of every existing task.
	slices.Reverse(normal)
	slices.Reverse(urgent)
	oldTasks, oldReceipts := e.db.Tasks, e.db.BulkReceipts
	e.db.Tasks = append(append(normal, oldTasks...), urgent...)
	e.db.Today += res.Created
	receipt := bulkReceipt{Key: key, Request: body, Result: res}
	e.db.BulkReceipts = keepBulkReceipt(receipt, oldReceipts)
	if err := e.saveAccess(e.accessCopy(), a, "tasks.bulk", res.BatchID); err != nil {
		e.db.Tasks, e.db.BulkReceipts = oldTasks, oldReceipts
		e.db.Today -= res.Created
		return BulkTaskResult{}, ErrBulkUnavailable
	}
	res.Items = slices.Clone(res.Items)
	return res, nil
}
