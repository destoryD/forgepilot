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
	reservation float64
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Repo        string    `json:"repo"`
	Source      string    `json:"source"`
	Status      string    `json:"status"`
	Attempt     int       `json:"attempt"`
	Max         int       `json:"max_attempts"`
	Created     time.Time `json:"created_at"`
	Updated     time.Time `json:"updated_at"`
	Next        time.Time `json:"next_run"`
	PR          string    `json:"pr_url"`
	Number      int       `json:"pr_number"`
	Head        string    `json:"head"`
	Branch      string    `json:"branch"`
	Summary     string    `json:"summary"`
	Error       string    `json:"error"`
	Files       []string  `json:"files"`
	Cost        float64   `json:"cost_usd"`
	Logs        []Event   `json:"logs"`
	Diff        string    `json:"diff"`
	Feedback    string    `json:"feedback"`
	Base        string    `json:"base"`
	ReservedPR  bool      `json:"reserved_pr"`
}
type State struct {
	Pending map[string]forge.Publication `json:"pending,omitempty"`
	Mode    string                       `json:"mode"`
	Paused  bool                         `json:"paused"`
	Day     string                       `json:"day"`
	Today   int                          `json:"today_tasks"`
	PRs     int                          `json:"today_prs"`
	Spent   float64                      `json:"spent_usd"`
	Tasks   []*Task                      `json:"tasks"`
	Scan    string                       `json:"last_scan"`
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
	cfg         Config
	forge       Forge
	models      Models
	test        Tester
	mu          sync.Mutex
	scanning    sync.Mutex
	db          State
	dirlock     *os.File
	path        string
	active      map[string]context.CancelFunc
	reserved    float64
	fault       error
	runnerProbe func(context.Context) error
	runnerDown  bool
	delay       time.Duration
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
	b, err := os.ReadFile(e.path)
	if errors.Is(err, os.ErrNotExist) {
		e.db.Mode = c.Mode
	} else if err != nil || json.Unmarshal(b, &e.db) != nil || e.db.Mode != c.Mode {
		guard.Close()
		return nil, errors.New("unreadable or invalid state: " + e.path)
	}
	if e.db.Pending == nil {
		e.db.Pending = map[string]forge.Publication{}
	}
	for _, t := range e.db.Tasks {
		if t == nil || t.ID == "" {
			guard.Close()
			return nil, errors.New("invalid task record")
		}
		switch t.Status {
		case "running", "testing", "reviewing", "publishing":
			if t.Attempt >= t.Max {
				t.fail("执行中断，已达到重试上限")
			} else {
				t.move("queued", "重启后恢复任务")
			}
		}
	}
	e.day()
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
		e.db.Day = d
		e.db.Today = 0
		e.db.PRs = 0
		e.db.Spent = 0
		for _, t := range e.db.Tasks {
			t.ReservedPR = false
		}
	}
}

// Mutations are serialized with state replacement. A failed write stalls the
// queue, including publication, until an operator fixes the storage issue.
func (e *Engine) save() error {
	if e.fault != nil {
		return e.fault
	}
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
	return os.Rename(f.Name(), path)
}
func (e *Engine) View() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	repos := []string{}
	for _, r := range e.cfg.Repos {
		repos = append(repos, r.Name)
	}
	public := e.db
	public.Pending = nil // only the operator's diff, never the private replay data
	return json.Marshal(struct {
		State
		Workers      int      `json:"workers"`
		Running      int      `json:"running"`
		Daily        int      `json:"daily_limit"`
		Limit        int      `json:"pr_limit"`
		Budget       float64  `json:"budget_usd"`
		Repos        []string `json:"repositories"`
		StorageFault bool     `json:"storage_fault"`
		Reserved     float64  `json:"reserved_usd"`
		AttemptUSD   float64  `json:"attempt_usd"`
	}{public, e.cfg.Workers, len(e.active), e.cfg.Daily, e.cfg.PRs, e.cfg.Budget, repos, e.fault != nil, e.reserved, e.cfg.reservation()})
}
func (t *Task) move(s, msg string) {
	t.Updated = now()
	t.Status = s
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
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.find(id)
	if t == nil {
		return errors.New("找不到任务")
	}
	switch action {
	case "cancel":
		if !slices.Contains([]string{"queued", "running", "testing", "reviewing"}, t.Status) {
			return errors.New("该任务当前无法取消")
		}
		if stop := e.active[id]; stop != nil {
			stop()
		}
		delete(e.db.Pending, id)
		t.move("cancelled", "操作员取消任务")
	case "retry":
		if t.Status != "failed" || e.active[id] != nil {
			return errors.New("仅支持重新执行已失败的任务")
		}
		t.Next = time.Time{}
		t.Max = t.Attempt + 1 + e.cfg.Retries
		t.Feedback = t.Error
		t.Error = ""
		t.move("queued", "操作员重新提交")
	default:
		return errors.New("不支持的操作")
	}
	return e.save()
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
	if !ok {
		return errors.New("仓库不在允许列表")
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
	t := &Task{ID: id, Key: key, Repo: r.Name, Base: r.Base, Title: x.title, Description: clip(x.description, 8000), Files: x.files, Source: x.source, Max: e.cfg.Retries + 1, Created: ts, Branch: "forgepilot/" + id}
	t.move("queued", "任务已加入队列")
	e.db.Tasks = append([]*Task{t}, e.db.Tasks...)
	e.db.Today++
	return e.save()
}
