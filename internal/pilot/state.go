package pilot

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type Event struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}
type Task struct {
	Repetition    repeatState  `json:"repeat_failure,omitzero"`
	PathInfo      taskPathInfo `json:"path_info,omitzero"`
	Paused        bool         `json:"paused,omitempty"`
	Labels        []string     `json:"labels,omitempty"`
	JournalDigest string       `json:"journal_digest,omitempty"`
	IssueNumber   int          `json:"issue_number,omitempty"`
	GoalID        string       `json:"goal_id,omitempty"`
	DependsOn     []string     `json:"depends_on,omitempty"`
	Calls         []CallRecord `json:"agent_calls,omitempty"`
	dispatch      *Config      // immutable, per-attempt snapshot on the worker's copy only
	ApprovalID    string       `json:"approval_id,omitempty"`
	reservation   float64
	ID            string    `json:"id"`
	Key           string    `json:"key"`
	Title         string    `json:"title"`
	Description   string    `json:"description"`
	Repo          string    `json:"repo"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	Archived      bool      `json:"archived"`
	Prioritized   bool      `json:"prioritized"`
	Attempt       int       `json:"attempt"`
	Max           int       `json:"max_attempts"`
	Created       time.Time `json:"created_at"`
	Updated       time.Time `json:"updated_at"`
	Next          time.Time `json:"next_run"`
	PR            string    `json:"pr_url"`
	Number        int       `json:"pr_number"`
	Head          string    `json:"head"`
	Branch        string    `json:"branch"`
	Summary       string    `json:"summary"`
	Error         string    `json:"error"`
	Files         []string  `json:"files"`
	Cost          float64   `json:"cost_usd"`
	Logs          []Event   `json:"logs"`
	Diff          string    `json:"diff"`
	Feedback      string    `json:"feedback"`
	Base          string    `json:"base"`
	ReservedPR    bool      `json:"reserved_pr"`
}
type State struct {
	BulkReceipts  []bulkReceipt                `json:"bulk_receipts,omitempty"`
	Inbox         map[string]InboxPreference   `json:"inbox,omitempty"`
	InboxPausedAt time.Time                    `json:"inbox_paused_at,omitzero"`
	History       map[string][]AttemptRecord   `json:"history,omitempty"`
	Webhooks      []WebhookDelivery            `json:"webhooks,omitempty"`
	Schedules     []Schedule                   `json:"schedules,omitempty"`
	RoleSpend     map[string]float64           `json:"role_spend_usd,omitempty"`
	RepoSpend     map[string]float64           `json:"repo_spend,omitempty"`
	Knowledge     map[string]RepoIndex         `json:"knowledge,omitempty"`
	Access        *AccessState                 `json:"access,omitempty"`
	Goals         []Goal                       `json:"goals,omitempty"`
	Schema        int                          `json:"schema_version"`
	Settings      *preferences                 `json:"settings,omitempty"`
	Pending       map[string]forge.Publication `json:"pending,omitempty"`
	Mode          string                       `json:"mode"`
	Paused        bool                         `json:"paused"`
	Day           string                       `json:"day"`
	Today         int                          `json:"today_tasks"`
	PRs           int                          `json:"today_prs"`
	Spent         float64                      `json:"spent_usd"`
	Tasks         []*Task                      `json:"tasks"`
	Scan          string                       `json:"last_scan"`
}
type Forge interface {
	BaseFailure(context.Context, string, string) (string, string, error)
	Issues(context.Context, string, string) ([]forge.Issue, error)
	Snapshot(context.Context, string, string) (forge.Snapshot, error)
	Publish(context.Context, forge.Publication) (forge.Pull, error)
	Status(context.Context, string, int) (forge.Status, error)
}
type Models interface {
	Propose(context.Context, agent.Task) (agent.Proposal, error)
	Review(context.Context, agent.Task, agent.Proposal) (agent.Review, error)
}
type Tester func(context.Context, string, []string, map[string]string) (string, error)
type Engine struct {
	revisionPulse  revisionPulse
	webhookEnabled bool
	allowance      allowanceState
	repoLoad       map[string]repoLoad
	goalTasks      map[string]*Task
	providerKeys   map[string]string
	providerPools  map[string]*agent.KeyPool
	defaults       Config
	started        time.Time
	changed        chan struct{}
	diagnosing     sync.Mutex
	polling        sync.Mutex
	cfg            Config
	forge          Forge
	models         Models
	test           Tester
	mu             sync.Mutex
	scanning       sync.Mutex
	db             State
	dirlock        *os.File
	path           string
	active         map[string]context.CancelFunc
	reserved       float64
	fault          error
	runnerProbe    func(context.Context) error
	runnerDown     bool
	delay          time.Duration
}

func Open(c Config, f Forge, m Models, test Tester) (*Engine, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Mode == "live" && (f == nil || m == nil || test == nil) {
		return nil, errors.New("live dependencies unavailable")
	}
	if err := os.MkdirAll(c.Data, 0700); err != nil {
		return nil, err
	}
	guard, err := lock(filepath.Join(c.Data, c.Mode+".lock"))
	if err != nil {
		return nil, fmt.Errorf("lock state (already running?): %w", err)
	}
	e := &Engine{cfg: c, forge: f, models: m, test: test, dirlock: guard, path: filepath.Join(c.Data, c.Mode+".json"), active: map[string]context.CancelFunc{}, delay: 700 * time.Millisecond}
	e.defaults, e.started, e.changed = c, now(), make(chan struct{})
	b, err := os.ReadFile(e.path)
	if errors.Is(err, os.ErrNotExist) {
		e.db.Mode = c.Mode
	} else if err != nil || json.Unmarshal(b, &e.db) != nil || e.db.Mode != c.Mode {
		guard.Close()
		return nil, errors.New("unreadable or invalid state: " + e.path)
	}
	if err := e.validateState(); err != nil {
		guard.Close()
		return nil, err
	}
	if e.db.Pending == nil {
		e.db.Pending = map[string]forge.Publication{}
	}
	if err := e.restoreSettings(); err != nil {
		guard.Close()
		return nil, err
	}
	for _, t := range e.db.Tasks {
		switch t.Status {
		case "running", "testing", "reviewing", "publishing":
			if t.Attempt >= t.Max {
				t.fail("执行中断，已达到重试上限")
			} else {
				t.move("queued", "重启后恢复任务")
			}
		}
	}
	e.recoverAttempts()
	if e.db.Schema < stateSchema && len(b) > 0 {
		if err = backupLegacy(e.path, e.db.Schema, b); err != nil {
			guard.Close()
			return nil, fmt.Errorf("legacy state backup: %w", err)
		}
	}
	e.db.Schema = stateSchema
	e.day()
	if err = e.restoreRepoSpend(); err != nil {
		guard.Close()
		return nil, err
	}
	if err = e.save(); err != nil {
		guard.Close()
		return nil, err
	}
	return e, nil
}
func (e *Engine) Close() error { return e.dirlock.Close() }
func (e *Engine) day() {
	d := now().Format("2006-01-02")
	if e.db.Day != d {
		e.invalidateView()
		e.db.Day = d
		e.db.Today = 0
		e.db.PRs = 0
		e.db.Spent = 0
		e.db.RepoSpend = nil
		e.db.RoleSpend = nil
		for _, t := range e.db.Tasks {
			t.ReservedPR = false
		}
	}
}

// Mutations are serialized with state replacement. A failed write stalls the
// queue, including publication, until an operator fixes the storage issue.
func (e *Engine) save() error {
	e.invalidateView()
	if e.fault != nil {
		return e.fault
	}
	e.refreshPauseLocked()
	err := replace(e.path, e.db)
	if err != nil {
		log.Printf("state write failed: %v", err)
		e.fault = err
		e.db.Paused = true
		for _, cancel := range e.active {
			cancel()
		}
	}
	return err
}
func replace(path string, db State) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(db)
	if err == nil {
		err = f.Sync()
	}
	if closing := f.Close(); err == nil {
		err = closing
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncParent(path)
}
func (e *Engine) View() ([]byte, error) {
	_, body, err := e.ViewSince("")
	return body, err
}

func (e *Engine) viewLocked(actor AccessEntry) ([]byte, error) {
	repos := []string{}
	visible := make([]Repo, 0, len(e.cfg.Repos))
	for _, r := range e.cfg.Repos {
		if !actor.AllowsRepo(r.Name) {
			continue
		}
		visible = append(visible, r)
		if e.disabled(r.Name) {
			continue
		}
		repos = append(repos, r.Name)
	}
	public := e.db
	public.BulkReceipts = nil
	public.History = nil
	public.Inbox = nil
	public.Settings = nil
	public.RepoSpend = nil
	public.Access = nil
	public.Knowledge = nil
	public.Goals = nil
	public.Schedules = nil
	public.Webhooks = nil
	public.Pending = nil // only the operator's diff, never the private replay data
	loads := e.currentRepoLoad()
	if actor.Restricted() {
		public.Tasks = make([]*Task, 0)
		for _, t := range e.db.Tasks {
			if actor.AllowsRepo(t.Repo) {
				public.Tasks = append(public.Tasks, t)
			}
		}
		public.Scan = ""
		public.RoleSpend = nil
		for repo := range loads {
			if !actor.AllowsRepo(repo) {
				delete(loads, repo)
			}
		}
	}
	actions := map[string][]string{}
	prices := e.cfg.routeEstimates()
	estimates := map[string]taskEstimate{}
	for _, t := range public.Tasks {
		if t.Status == "queued" {
			_, replay := e.db.Pending[t.ID]
			estimates[t.ID] = prices.forTask(t, replay)
		}
		for _, name := range []string{"prioritize", "pause", "resume", "cancel", "retry", "archive", "restore"} {
			if e.checkAction(t, name) == nil {
				actions[t.ID] = append(actions[t.ID], name)
			}
		}
	}
	public.Tasks = e.visibleTaskPaths(public.Tasks)
	return json.Marshal(struct {
		State
		RepoLimits    map[string]repoLoad     `json:"repo_limits"`
		Workers       int                     `json:"workers"`
		Running       int                     `json:"running"`
		Daily         int                     `json:"daily_limit"`
		Limit         int                     `json:"pr_limit"`
		Budget        float64                 `json:"budget_usd"`
		Repos         []string                `json:"repositories"`
		StorageFault  bool                    `json:"storage_fault"`
		Reserved      float64                 `json:"reserved_usd"`
		AttemptUSD    float64                 `json:"attempt_usd"`
		Scanners      []string                `json:"scanners"`
		Approval      bool                    `json:"require_approval"`
		Actions       map[string][]string     `json:"actions"`
		InboxEvents   []InboxEvent            `json:"inbox_events"`
		TaskEstimates map[string]taskEstimate `json:"task_estimates"`
	}{public, loads, e.cfg.Workers, len(e.active), e.cfg.Daily, e.cfg.PRs, e.cfg.Budget, repos, e.fault != nil, e.reserved, prices.maximum(visible), e.cfg.Scanners, e.cfg.Approval, actions, e.visibleInboxLocked(actor), estimates})
}
func (t *Task) move(s, msg string) {
	t.Updated = now()
	t.Status = s
	switch s {
	case "queued", "running", "testing", "reviewing":
	default:
		// Approval, publication and terminal states all end a retry chain.
		t.Repetition = repeatState{}
	}
	if s != "queued" {
		t.Prioritized = false
	}
	t.Logs = append(t.Logs, Event{t.Updated, clip(msg, 1000)})
	if len(t.Logs) > 80 {
		t.Logs = t.Logs[len(t.Logs)-80:]
	}
}
func (t *Task) fail(msg string) { t.Error = clip(msg, 1500); t.move("failed", msg) }
func (e *Engine) find(id string) *Task {
	for _, t := range e.db.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}
func (e *Engine) Pause(p bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.db.Paused = p
	return e.save()
}
func (e *Engine) Action(id, action string) error {
	return e.Batch([]string{id}, action)
}

type candidate struct {
	repo, source, key, title, description string
	files                                 []string
}

func (e *Engine) Create(repo, title, description string) error {
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\r\n") || utf8.RuneCountInString(title) > 160 || utf8.RuneCountInString(description) > 4000 {
		return errors.New("标题须为 1–160 个字符，描述最多 4000 个字符")
	}
	return e.enqueue(candidate{repo, "manual", strings.ToLower(title), title, description, nil})
}

var duplicate = errors.New("任务已存在")
var quota = errors.New("今日任务已达上限")

func (e *Engine) enqueue(x candidate) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	r, ok := e.cfg.repo(x.repo)
	if e.disabled(x.repo) {
		return errors.New("仓库已停用，请在系统设置中启用")
	}
	if !ok {
		return errors.New("仓库不在允许列表")
	}
	if fileScanner(x.source) && (len(x.files) > 2 || slices.ContainsFunc(x.files, func(name string) bool { return !allowed(r, name) })) {
		return errTaskPathScope
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(x.repo+"\x00"+x.source+"\x00"+x.key)))
	for _, t := range e.db.Tasks {
		if t.Key == key && t.Status != "cancelled" && (x.source != "manual" || !slices.Contains([]string{"merged", "closed"}, t.Status)) {
			return duplicate
		}
	}
	if e.db.Today >= e.cfg.Daily {
		return quota
	}
	ts := now()
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(key+ts.String())))[:16]
	t := &Task{ID: id, Key: key, Repo: r.Name, Base: r.Base, Title: x.title, Description: clip(x.description, 8000), Files: x.files, Source: x.source, Max: e.cfg.Retries + 1, Created: ts, Branch: e.cfg.Workflow.branch(id)}
	if x.source == "issue" {
		t.IssueNumber, _ = strconv.Atoi(x.key)
	}
	if fileScanner(x.source) {
		t.PathInfo.Origin = slices.Clone(x.files)
	}
	t.move("queued", "任务已加入队列")
	e.db.Tasks = append([]*Task{t}, e.db.Tasks...)
	e.db.Today++
	if err := e.save(); err != nil {
		e.db.Tasks = e.db.Tasks[1:]
		e.db.Today--
		return errors.New("任务写入失败，调度已暂停")
	}
	return nil
}
