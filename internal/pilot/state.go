package pilot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/observability"
)

type Event struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}
type Task struct {
	ReviewStop    reviewStop         `json:"review_stop,omitempty"`
	ReviewSource  sourceAttempt      `json:"review_source_attempt,omitempty"`
	goalPaths     []string           // worker-local list of authorized direct dependency paths
	advice        *adviceHandoff     // one execution only, never persisted or recovered for review
	reviewDraft   *reviewCandidate   // consumed on dispatch, never a publication journal
	binding       PullIdentity       // frozen at dispatch or sync, never in the task JSON
	ManualRepair  bool               `json:"manual_repair,omitempty"`
	repairCheck   *repairObservation // worker-local only, never used on journal replay
	issueCheck    *issueObservation  // shared by roles of one worker only
	Repetition    repeatState        `json:"repeat_failure,omitzero"`
	PathInfo      taskPathInfo       `json:"path_info,omitzero"`
	Paused        bool               `json:"paused,omitempty"`
	Labels        []string           `json:"labels,omitempty"`
	JournalDigest string             `json:"journal_digest,omitempty"`
	IssueNumber   int                `json:"issue_number,omitempty"`
	GoalID        string             `json:"goal_id,omitempty"`
	DependsOn     []string           `json:"depends_on,omitempty"`
	Calls         []CallRecord       `json:"agent_calls,omitempty"`
	dispatch      *Config            // immutable, per-attempt snapshot on the worker's copy only
	routeCap      float64            // frozen winning cap, including a return to default profiles
	ApprovalID    string             `json:"approval_id,omitempty"`
	reservation   float64
	charges       costSum   // in-memory compensation for Cost, seeded from the saved total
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
	TokenArchive     *tokenArchive                `json:"token_archive,omitempty"`
	ReviewCandidates reviewCandidates             `json:"review_candidates,omitempty"`
	Bindings         pullBindings                 `json:"pr_bindings,omitempty"`
	RestoreSource    restoreSchema                `json:"restore_source_schema,omitempty"`
	RestoreReview    RestoreReview                `json:"restore_review,omitzero"`
	Proofs           publicationProofs            `json:"publication_proofs,omitempty"`
	Inflight         []callIntent                 `json:"inflight_calls,omitempty"`
	Plans            []planReceipt                `json:"goal_plans,omitempty"`
	BulkReceipts     []bulkReceipt                `json:"bulk_receipts,omitempty"`
	ScanReceipts     scanReceipts                 `json:"scan_receipts,omitempty"`
	Inbox            map[string]InboxPreference   `json:"inbox,omitempty"`
	InboxPausedAt    time.Time                    `json:"inbox_paused_at,omitzero"`
	History          map[string][]AttemptRecord   `json:"history,omitempty"`
	Webhooks         []WebhookDelivery            `json:"webhooks,omitempty"`
	Schedules        []Schedule                   `json:"schedules,omitempty"`
	RoleSpend        map[string]float64           `json:"role_spend_usd,omitempty"`
	RepoSpend        map[string]float64           `json:"repo_spend,omitempty"`
	Knowledge        map[string]RepoIndex         `json:"knowledge,omitempty"`
	Access           *AccessState                 `json:"access,omitempty"`
	Goals            []Goal                       `json:"goals,omitempty"`
	Schema           int                          `json:"schema_version"`
	Settings         *preferences                 `json:"settings,omitempty"`
	Pending          map[string]forge.Publication `json:"pending,omitempty"`
	Mode             string                       `json:"mode"`
	Paused           bool                         `json:"paused"`
	Day              string                       `json:"day"`
	Today            int                          `json:"today_tasks"`
	PRs              int                          `json:"today_prs"`
	Spent            float64                      `json:"spent_usd"`
	Tasks            []*Task                      `json:"tasks"`
	Scan             string                       `json:"last_scan"`
}
type Forge interface {
	BaseFailure(context.Context, string, string) (string, string, error)
	Issues(context.Context, string, string) ([]forge.Issue, error)
	CheckIssue(context.Context, string, string, int) (forge.Issue, error)
	Snapshot(context.Context, string, string) (forge.Snapshot, error)
	PublishTracked(context.Context, forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error)
	Status(context.Context, string, int) (forge.Status, error)
}
type Models interface {
	Propose(context.Context, agent.Task) (agent.Proposal, error)
	Review(context.Context, agent.Task, agent.Proposal) (agent.Review, error)
}
type Tester func(context.Context, string, []string, map[string]string) (string, error)
type Engine struct {
	providerChecks  map[string]providerCheckState
	accountSessions []accountSession // oldest first, never persisted
	accountKDF      chan struct{}
	logReaders      int
	planCancel      context.CancelFunc
	planWindow      string // in-memory quote scope, rotated when a receipt is evicted
	revisionPulse   revisionPulse
	webhookEnabled  bool
	allowance       allowanceState
	dailySums       dailyCostSums
	repoLoad        map[string]repoLoad
	goalTasks       map[string]*Task
	goalSteps       map[string][]*Task // immutable plan order, independent of queue priority
	providerKeys    map[string]string
	providerPools   map[string]*agent.KeyPool
	defaults        Config
	started         time.Time
	changed         chan struct{}
	diagnosing      sync.Mutex
	polling         sync.Mutex
	cfg             Config
	forge           Forge
	models          Models
	test            Tester
	mu              sync.Mutex
	scanning        sync.Mutex
	previewRead     *previewRead
	scanPreviewKey  [32]byte
	db              State
	dirlock         *os.File
	githubCooldown  *githubCooldown
	path            string
	active          map[string]context.CancelFunc
	reserved        float64
	fault           error
	syncStateDir    func(string) error
	runnerProbe     *runnerProbe
	localProbe      bool
	runnerDown      bool
	delay           time.Duration
	modelSeatWait   time.Duration
}

func Open(c Config, f Forge, m Models, test Tester) (*Engine, error) {
	return OpenWithProviderKeys(c, f, m, test, nil, nil)
}

// OpenWithProviderKeys verifies the deployment and active overrides with
// all loaded credentials before startup recovery can mutate the volume.
func OpenWithProviderKeys(c Config, f Forge, m Models, test Tester, keys map[string]string, pools map[string]*agent.KeyPool) (*Engine, error) {
	e := &Engine{
		cfg: c, forge: f, models: m, test: test, active: map[string]context.CancelFunc{},
		delay: 700 * time.Millisecond, modelSeatWait: 30 * time.Second,
	}
	rand.Read(e.scanPreviewKey[:])
	e.SetProviderKeys(keys)
	e.SetProviderPools(pools)
	if err := e.validateDeployment(c); err != nil {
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
	e.dirlock, e.path = guard, filepath.Join(c.Data, c.Mode+".json")
	if err := checkStateCommit(e.path); err != nil {
		guard.Close()
		return nil, err
	}
	if runtime.GOOS != "windows" {
		e.syncStateDir = syncParent
	}
	e.defaults, e.started, e.changed = c, now(), make(chan struct{})
	e.accountKDF = make(chan struct{}, 2)
	b, err := os.ReadFile(e.path)
	if errors.Is(err, os.ErrNotExist) {
		e.db.Mode = c.Mode
	} else if err != nil || !decodeStoredState(b, &e.db) || e.db.Mode != c.Mode {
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
	e.scrubKnowledge()
	waitingForPR := e.interruptedQuotaWaits()
	// Settle uncertain model calls before ordinary restart requeueing.
	e.day()
	e.db.openTokenArchive()
	e.recoverCalls()
	for _, t := range e.db.Tasks {
		// In-flight accounting has precedence. If a sibling returned an
		// explicit rejection, recover that verdict ahead of service errors.
		if t.ReviewStop == sdkSettledStop && !interruptedReviewRejected(t, e.openAttempt(t.ID)) {
			t.ReviewStop = reviewService
			t.fail("模型调用已结算，服务在完成任务记录前中断。请核对模型设置、执行记录和费用后手动重试。")
			if a := e.openAttempt(t.ID); a != nil {
				a.Failure = "模型调用停止后中断"
			}
			continue
		}
		if t.Status == "reviewing" && e.stopInterruptedReview(t) {
			continue
		}
		if t.Status == "running" && waitingForPR[t.ID] {
			t.Attempt--
			t.Next = time.Time{}
			t.move("queued", "重启时恢复未发送的已批准补丁，等待新 PR 额度")
			continue
		}
		switch t.Status {
		case "running", "testing", "reviewing", "publishing":
			if t.Attempt >= t.Max {
				t.fail("执行中断，已达到重试上限")
			} else {
				t.move("queued", "重启后恢复任务")
				if e.db.needsReview() {
					t.Paused = true
					t.move("queued", "备份时任务正在执行，已单独暂停。请核对进度与费用，恢复排队可能重复已完成的工作")
				}
			}
		}
	}
	e.recoverAttempts()
	e.initializePublicationProofs()
	e.db.initializeBindings()
	e.initializeReviewCandidates()
	e.quarantineRestoredWork()
	if e.db.Schema < stateSchema && len(b) > 0 {
		backupPath := e.path
		if e.db.needsReview() {
			// Never replace the pre-upgrade backup or collide with another restore.
			backupPath += ".restore-" + e.db.RestoreReview.ID
		}
		if err = backupLegacy(backupPath, e.db.Schema, b); err != nil {
			guard.Close()
			return nil, fmt.Errorf("legacy state backup: %w", err)
		}
	}
	e.db.Schema = stateSchema
	e.recoverPlan()
	if err = e.restoreRepoSpend(); err != nil {
		guard.Close()
		return nil, err
	}
	if err = e.save(); err != nil {
		guard.Close()
		return nil, err
	}
	e.attachGitHubCooldown()
	return e, nil
}

// A refusal takes priority over successful calls in the same wave. The
// receipt cannot reconstruct those instructions. An unpaid interruption
// can reuse an attempt number, so inspect only this open attempt's calls.
func (e *Engine) stopInterruptedReview(t *Task) bool {
	a := e.openAttempt(t.ID)
	if !interruptedReviewRejected(t, a) {
		return e.stopAfterReviewCalls(t, a)
	}
	a.Failure = "审查要求修改，反馈保存前中断"
	t.fail("本轮审查要求修改，服务在保存反馈前中断。已停止自动执行，请核对补丁和模型费用后手动重试。")
	return true
}

func (e *Engine) Close() error {
	if e.githubCooldown != nil {
		e.githubCooldown.close()
	}
	return e.dirlock.Close()
}

// A single persisted ledger cannot recover yesterday's counters. Keep the
// highest valid UTC day across host clock corrections and restarts. Timeouts,
// schedules and remote cooldowns must still follow the actual clock.
func (e *Engine) accountingDay(at time.Time) string {
	wall := at.UTC().Format(time.DateOnly)
	if saved := e.db.Day; saved > wall {
		if _, err := time.Parse(time.DateOnly, saved); err == nil {
			return saved
		}
	}
	return wall
}

// A durable call intent doubles as the charge's day on crash recovery.
// Keep its timestamp inside the accounting day even on a corrected host.
func (e *Engine) chargeTime(at time.Time) time.Time {
	if at.UTC().Format(time.DateOnly) < e.db.Day {
		if start, err := time.Parse(time.DateOnly, e.db.Day); err == nil {
			return start
		}
	}
	return at
}

func (e *Engine) day() {
	e.dayAt(now())
}

func (e *Engine) dayAt(at time.Time) {
	d := e.accountingDay(at)
	if e.db.Day != d {
		e.invalidateView()
		e.db.Day = d
		e.db.trimTokenArchive()
		e.db.Today = 0
		e.db.PRs = 0
		e.db.Spent = 0
		e.db.RepoSpend = nil
		e.db.RoleSpend = nil
		e.dailySums = dailyCostSums{}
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
	err := writeSnapshot(e.path, e.db, e.syncStateDir)
	if err != nil {
		observability.Record(observability.StorageFailed)
		e.fault = err
		e.db.Paused = true
		if e.planCancel != nil {
			e.planCancel()
		}
		for _, cancel := range e.active {
			cancel()
		}
	}
	return err
}
func replace(path string, db any) error {
	return writeSnapshot(path, db, nil)
}

func writeSnapshot(path string, db any, syncDir func(string) error) error {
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
	if syncDir != nil {
		return commitSnapshot(f.Name(), path, syncDir)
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

func (e *Engine) dashboardLocked(actor AccessEntry) dashboardView {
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
	public.TokenArchive = nil
	public.ReviewCandidates = nil
	public.Bindings = nil
	public.RestoreReview = RestoreReview{}
	public.Inflight = nil
	public.Plans = nil
	public.BulkReceipts = nil
	public.ScanReceipts = nil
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
	public.Proofs = nil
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
	checked := goalVisibility{}
	prices := e.cfg.routeEstimates()
	estimates := map[string]TaskEstimate{}
	for _, t := range public.Tasks {
		// Route metadata can reveal the length of redacted requirements.
		if t.Status == "queued" && !e.hideTaskContent(t, checked) {
			_, replay := e.db.Pending[t.ID]
			estimates[t.ID] = prices.forTask(t, replay)
		}
		candidates := []string{"prioritize", "pause", "resume", "cancel", "retry", "archive", "restore"}
		if t.Archived {
			// Historical rows need only the restore check.
			candidates = []string{"restore"}
		}
		for _, name := range candidates {
			if e.checkAction(t, name, checked) == nil {
				actions[t.ID] = append(actions[t.ID], name)
			}
		}
	}
	return dashboardView{
		RestoreRequired: e.db.needsReview(),
		State:           public, RepoLimits: loads, Workers: e.cfg.Workers, Running: e.runningCount(),
		Daily: e.cfg.Daily, Limit: e.cfg.PRs, Budget: e.cfg.Budget, Repos: repos,
		StorageFault: e.fault != nil, Reserved: e.reserved, AttemptUSD: prices.displayMaximum(visible),
		Scanners: e.cfg.Scanners, Approval: e.cfg.Approval, Actions: actions,
		InboxEvents: e.visibleInboxLocked(actor), TaskEstimates: estimates,
	}
}
func (t *Task) move(s, msg string) {
	t.Updated = now()
	t.Status = s
	// Siblings may register after a terminal model receipt in the same
	// parallel wave. Never erase the stop until that wave has drained.
	if t.ReviewStop == sdkSettledStop {
		if s != "running" && s != "reviewing" {
			t.ReviewStop = ""
		}
	} else if s != "failed" {
		t.ReviewStop = ""
	}
	switch s {
	case "queued", "running", "testing", "reviewing":
	default:
		// Approval, publication and terminal states all end a retry chain.
		t.Repetition = repeatState{}
	}
	if s != "queued" {
		t.ReviewSource = 0
		t.Prioritized = false
		t.ManualRepair = false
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
	if !p && e.db.needsReview() {
		return ErrRestoreRequired
	}
	if e.fault != nil {
		return accessWriteError
	}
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

func (x candidate) taskKey() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(x.repo+"\x00"+x.source+"\x00"+x.key)))
}

func (x candidate) pathsAllowed(r Repo) bool {
	return !fileScanner(x.source) || len(x.files) <= 2 && !slices.ContainsFunc(x.files, func(name string) bool { return !allowed(r, name) })
}

// Trim spacing, but leave line breaks and controls visible to validation.
func manualTitle(title string) string {
	return strings.TrimFunc(title, func(r rune) bool { return unicode.Is(unicode.Zs, r) })
}

func manualTaskError(r Repo, title, description string) string {
	switch {
	case title == "" || !goalField(title, 160, false) || strings.ContainsAny(title, "\u2028\u2029"):
		return "标题须为 1–160 个字符，不能含换行或控制字符"
	case !goalField(description, 4000, true):
		return "描述最多 4000 个字符，不能含异常控制字符"
	case namesExcludedPath(r, title) || namesExcludedPath(r, description):
		return "标题或描述引用了仓库排除的路径"
	}
	return ""
}

func (e *Engine) Create(repo, title, description string) error {
	return e.enqueue(candidate{repo: repo, source: "manual", title: title, description: description})
}

var duplicate = errors.New("任务已存在")
var quota = errors.New("今日任务已达上限")

func (e *Engine) enqueue(x candidate) error {
	return e.enqueueContext(context.Background(), x, nil)
}

func (e *Engine) enqueueContext(ctx context.Context, x candidate, plan *Schedule) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Disabling a plan cancels its context while holding the same lock.
	// A scan may have finished reading before that write and waited here.
	if err := ctx.Err(); err != nil {
		return err
	}
	r, ok := e.cfg.repo(x.repo)
	if e.disabled(x.repo) {
		return errors.New("仓库已停用，请在系统设置中启用")
	}
	if !ok {
		return errors.New("仓库不在允许列表")
	}
	if x.source == "manual" {
		x.title = manualTitle(x.title)
		if msg := manualTaskError(r, x.title, x.description); msg != "" {
			return errors.New(msg)
		}
		x.key = strings.ToLower(x.title)
	}
	if !x.pathsAllowed(r) {
		return errTaskPathScope
	}
	e.day()
	key := x.taskKey()
	for _, t := range e.db.Tasks {
		if t.Key == key && e.holdsTaskKey(t) {
			return duplicate
		}
		if x.source == "manual" && x.repo == t.Repo && e.cancelledCopyKey(t) == key && e.sameCopyDescription(t, x.description) {
			return duplicate
		}
	}
	if e.db.Today >= e.cfg.Daily {
		return quota
	}
	// The worker owns a copy. Edits can replace the schedules slice during
	// repository I/O, so locate the original minute again under the lock.
	var run *Schedule
	if plan != nil {
		i := e.scheduleIndex(plan.ID)
		if i < 0 {
			return context.Canceled
		}
		run = &e.db.Schedules[i]
		if run.LastStatus != "running" || !run.LastMinute.Equal(plan.LastMinute) ||
			run.Repo != r.Name || run.Base != r.Base || run.Source != x.source {
			return context.Canceled
		}
	}
	ts := now()
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(key+ts.String())))[:16]
	t := e.queuedCandidate(x, r, key, id, ts)
	e.db.Tasks = append([]*Task{t}, e.db.Tasks...)
	e.db.Today++
	if run != nil {
		run.LastAdded++
	}
	if err := e.save(); err != nil {
		e.db.Tasks = e.db.Tasks[1:]
		e.db.Today--
		if run != nil {
			run.LastAdded--
		}
		return errors.New("任务写入失败，调度已暂停")
	}
	return nil
}

// All discovered tasks use the same source identity and original path guards.
// The caller checks admission and persists either one task or a complete batch.
func (e *Engine) queuedCandidate(x candidate, r Repo, key, id string, ts time.Time) *Task {
	// Keep the historical byte limit for discovery and Issue revalidation.
	// Manual input is already bounded in Unicode characters.
	if x.source != "manual" {
		x.description = clip(x.description, 8000)
	}
	t := &Task{ID: id, Key: key, Repo: r.Name, Base: r.Base, Title: x.title, Description: x.description, Files: x.files, Source: x.source, Max: e.cfg.Retries + 1, Created: ts, Branch: e.cfg.Workflow.branch(id)}
	if x.source == "issue" {
		t.IssueNumber, _ = strconv.Atoi(x.key)
	}
	if fileScanner(x.source) {
		t.PathInfo.Origin = slices.Clone(x.files)
	}
	t.move("queued", "任务已加入队列")
	return t
}
