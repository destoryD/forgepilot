package pilot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

// A pre-v3 server cannot enforce repository grants. A pre-v4 server
// cannot safely recover an interrupted paid task invocation. Pre-v5 servers
// would silently drop accounts when rewriting the access registry.
// Pre-v6 servers cannot distinguish a remote write awaiting confirmation
// from a verified patch which has not been sent yet.
// Pre-v7 servers cannot enforce the separate administrator review after a
// live restore. Preserve a marker attached to an older snapshot on upgrade.
// Pre-v8 servers discard persistent remote identities after publication.
// Older versions could dispatch an authorized review retry as ordinary coding.
// Pre-v10 servers would drop per-schedule caps and admit extra paid tasks.
const stateSchema = 10

// CheckState shares startup validation with the offline volume restore path.
func CheckState(mode string, input io.Reader) error {
	_, err := checkSnapshot(mode, input, false)
	return err
}

// CheckRestoreReview is a distinct capability probe for deployment tools.
// A legacy checker could accept a state file while ignoring the review.
func CheckRestoreReview(mode string, input io.Reader) error {
	_, err := checkSnapshot(mode, input, true)
	return err
}

// CheckScheduleCounts requires proof that the reader preserves a verified
// count even when a running schedule is recovered as interrupted.
func CheckScheduleCounts(mode string, input io.Reader) error {
	s, err := checkSnapshot(mode, input, false)
	if err != nil {
		return err
	}
	for _, plan := range s.Schedules {
		if plan.LastAddedKnown {
			return nil
		}
	}
	return errors.New("no verified schedule count requiring preservation")
}

func checkSnapshot(mode string, input io.Reader, requireReview bool) (*State, error) {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" && mode != "demo" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return nil, errors.New("unreadable state or mode mismatch")
	}
	if requireReview && !e.db.needsReview() {
		return nil, errRestoreInvalid
	}
	if err := e.validateState(); err != nil {
		return nil, err
	}
	return &e.db, nil
}

// Refuse newer or internally inconsistent state before touching the source.
// A pending journal entry has authority to publish a patch without a new
// model run. It must never be attached to a different task or orphaned.
func (e *Engine) validateState() error {
	s := &e.db
	if s.needsReview() && (s.Mode != "live" || !s.Paused || !s.RestoreReview.valid()) {
		return errRestoreInvalid
	}
	if err := s.Settings.validateStoredPolicies(s.Schema); err != nil {
		return err
	}
	if err := e.validateSchedules(); err != nil {
		return err
	}
	if err := e.validateWebhooks(); err != nil {
		return err
	}
	if s.Schema < 0 || s.Schema > stateSchema {
		return fmt.Errorf("unsupported state schema %d, expected 0..%d", s.Schema, stateSchema)
	}
	if s.Today < 0 || s.PRs < 0 || s.Spent < 0 {
		return errors.New("invalid daily counters")
	}
	seen := make(map[string]bool, len(s.Tasks))
	for _, t := range s.Tasks {
		if t == nil || t.ID == "" || seen[t.ID] || t.Repo == "" || t.Base == "" || t.Branch == "" || t.Attempt < 0 || t.Max < 1 || t.Cost < 0 {
			return errors.New("invalid or duplicate task record")
		}
		seen[t.ID] = true
		for _, c := range t.Calls {
			if c.ReviewRejected && (s.Schema < 10 || s.Mode != "live" || c.Stage != "review" || c.Status != "ok") {
				return errReviewDecision
			}
			if c.GoalContextFiles != 0 && (s.Schema < 9 || s.Mode != "live" || t.Source != "goal" || len(t.DependsOn) == 0 ||
				c.GoalContextFiles > maxGoalContext || (c.Status != "ok" && c.Status != "failed") || (c.Stage != "plan" && c.Stage != "code")) {
				return errors.New("unexpected goal context file count")
			}
			if c.RateLimitRetries != 0 && (s.Mode != "live" || c.Fallback || (c.Status != "ok" && c.Status != "failed") ||
				(c.Stage != "plan" && c.Stage != "code" && c.Stage != "review")) {
				return errors.New("unexpected model retry count")
			}
		}
		if !t.Repetition.valid(t) {
			return errors.New("invalid repeated failure state")
		}
		if !t.PathInfo.valid() {
			return errors.New("invalid task path provenance")
		}
		if t.Paused && (s.Schema < 2 || t.Status != "queued" || t.Archived) {
			return errors.New("only queued tasks can be paused")
		}
		if labels, err := normalizeTaskLabels(t.Labels); err != nil || !slices.Equal(t.Labels, labels) {
			return errors.New("invalid task labels")
		}
		switch t.Status {
		case "queued", "running", "testing", "reviewing", "publishing", "awaiting_approval", "pr_open", "failed", "cancelled", "closed", "merged":
		default:
			return errors.New("unknown task status")
		}
		p, exists := s.Pending[t.ID]
		if t.ManualRepair && (s.Schema < 6 || s.Mode != "live" || t.Status != "queued" || t.Number <= 0 || t.Head == "" || t.PR == "" || exists) {
			return errors.New("invalid manual PR repair")
		}
		if exists && s.Schema == 0 {
			if p.PreparedAt.IsZero() {
				p.PreparedAt = t.Updated
			}
			if p.PreparedAt.IsZero() {
				p.PreparedAt = t.Created
			}
			if p.ExpectedPR == 0 {
				p.ExpectedPR = t.Number
			}
			s.Pending[t.ID] = p
		}
		if (t.Status == "awaiting_approval") != (t.ApprovalID != "") || !exists && (t.Status == "awaiting_approval" || t.Status == "publishing" && s.Mode == "live") {
			return errors.New("missing approval or publication journal")
		}
		if exists && t.JournalDigest == "" && s.Schema < 6 {
			t.JournalDigest = digest(p)
		}
		if exists && t.JournalDigest != digest(p) || !exists && t.JournalDigest != "" {
			return errors.New("publication checksum mismatch")
		}
		if exists && (!slices.Contains([]string{"queued", "running", "publishing", "awaiting_approval", "failed"}, t.Status) || t.Archived ||
			p.Base != t.Base || p.Repo != t.Repo || p.Branch != t.Branch || p.ExpectedHead != t.Head || p.ExpectedPR != t.Number || p.PreparedAt.IsZero() || len(p.Changes) == 0) {
			return errors.New("inconsistent publication journal")
		}
	}
	for id := range s.Pending {
		if !seen[id] {
			return errors.New("orphaned publication journal")
		}
	}
	if err := s.validatePublicationProofs(); err != nil {
		return err
	}
	if err := s.validateBindings(); err != nil {
		return err
	}
	if err := s.validateWorkflowFields(); err != nil {
		return err
	}
	if err := s.validateReviewCandidates(); err != nil {
		return err
	}
	if err := validateRoleSpend(s.RoleSpend); err != nil {
		return err
	}
	if err := s.validateRepoSpend(); err != nil {
		return err
	}
	if s.Schema < 5 && s.Access != nil && s.Access.Users != nil {
		return errors.New("unexpected user accounts in legacy state")
	}
	if s.Schema < 3 && s.Access != nil {
		for i, t := range s.Access.Tokens {
			if t.Scope != "" || t.Repositories != nil {
				return errors.New("unexpected repository grant in legacy state")
			}
			s.Access.Tokens[i].Scope = "all"
		}
	}
	if err := s.Access.validate(); err != nil {
		return err
	}
	if err := s.validateBulkReceipts(); err != nil {
		return err
	}
	if err := s.validateScanReceipts(); err != nil {
		return err
	}
	if err := s.validateTokenArchive(); err != nil {
		return err
	}
	if err := s.validatePlans(); err != nil {
		return err
	}
	if err := s.validateInbox(); err != nil {
		return err
	}
	if err := validateKnowledge(s.Knowledge); err != nil {
		return err
	}
	if err := e.validateAttempts(); err != nil {
		return err
	}
	if err := e.validateInflight(); err != nil {
		return err
	}
	return e.validateGoals()
}

// Preserve exact bytes before the first replacement. Never overwrite a
// previous backup, even on retry after an interrupted migration.
func backupLegacy(path string, version int, raw []byte) error {
	backup := fmt.Sprintf("%s.v%d.bak", path, version)
	if err := ensureLegacyBackup(backup, raw, (*os.File).Sync); err != nil {
		return err
	}
	return syncParent(backup)
}

func ensureLegacyBackup(backup string, raw []byte, syncFile func(*os.File) error) error {
	info, err := os.Lstat(backup)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("legacy backup must be a regular file")
		}
		f, err := os.Open(backup)
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, b) {
			return fmt.Errorf("existing %s differs, preserve it separately before retrying", filepath.Base(backup))
		}
		// A previous attempt may have failed to sync these bytes. Windows
		// cannot flush a read-only handle.
		if runtime.GOOS == "windows" {
			return nil
		}
		return syncFile(f)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Sync a private file before publishing it exclusively. The caller syncs
	// the directory after the temporary name has been removed.
	f, err := os.CreateTemp(filepath.Dir(backup), ".migration-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = syncFile(f)
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return preserveSnapshot(f.Name(), backup)
}

func syncParent(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
