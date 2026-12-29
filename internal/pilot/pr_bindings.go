package pilot

import (
	"encoding/json"
	"errors"

	"forgepilot/internal/forge"
)

var (
	errPRBinding     = errors.New("原 PR 尚未核对数字身份，请由部署管理员打开任务详情核对")
	errPRReplaced    = errors.New("GitHub 仓库或 PR 数字身份已变化，已停止自动处理，请人工核对")
	errStoredBinding = errors.New("invalid PR identity binding")
)

// Store private database IDs separately from the public task. A branch,
// commit and PR number can all be reused in a replacement repository.
type PullIdentity struct {
	RepoID int64 `json:"repo_id"`
	PRID   int64 `json:"pr_id"`
}
type pullBindings map[string]PullIdentity

func (p PullIdentity) valid() bool { return p.RepoID > 0 && p.PRID > 0 }
func (p PullIdentity) matches(s forge.Status) bool {
	return p.valid() && p.RepoID == s.RepoID && p.PRID == s.PRID
}

func (b *pullBindings) UnmarshalJSON(raw []byte) error {
	var row map[string]json.RawMessage
	if json.Unmarshal(raw, &row) != nil || row == nil {
		return errStoredBinding
	}
	out := make(pullBindings, len(row))
	for id, value := range row {
		var keys map[string]json.RawMessage
		var pin PullIdentity
		if id == "" || json.Unmarshal(value, &keys) != nil || len(keys) != 2 || json.Unmarshal(value, &pin) != nil || !pin.valid() {
			return errStoredBinding
		}
		out[id] = pin
	}
	*b = out
	return nil
}

func (s *State) validateBindings() error {
	if s.Bindings != nil && (s.Schema < 8 || s.Mode != "live") {
		return errStoredBinding
	}
	n := 0
	for _, t := range s.Tasks {
		// An incomplete legacy correction must not be mistaken for a new PR
		// and dispatched as an initial generation with no identity preflight.
		if s.Mode == "live" && (t.Number < 0 || t.Number == 0 && (t.Head != "" || t.PR != "" || t.Status == "pr_open") ||
			t.Number > 0 && (t.Head == "" || t.PR == "" || t.Branch == t.Base)) {
			return errStoredBinding
		}
		pin, exists := s.Bindings[t.ID]
		if exists {
			if t.Number <= 0 || !pin.valid() {
				return errStoredBinding
			}
			n++
		}
		pub, pending := s.Pending[t.ID]
		if !pending {
			continue
		}
		proof := s.Proofs[t.ID]
		if pub.ExpectedRepoID != 0 || pub.ExpectedPRID != 0 {
			if !exists || pub.ExpectedPR <= 0 || pin.RepoID != pub.ExpectedRepoID || pin.PRID != pub.ExpectedPRID {
				return errStoredBinding
			}
		} else if exists && proof.PRID == 0 {
			// Only an old in-flight proof can authenticate an unmodified legacy
			// digest. A newly bound approval or ready entry must pin both IDs.
			return errStoredBinding
		}
		if proof.PRID > 0 && exists && (pin.RepoID != proof.RepoID || pin.PRID != proof.PRID) {
			return errStoredBinding
		}
	}
	if len(s.Bindings) != n {
		return errStoredBinding
	}
	return nil
}

// An old checkpoint for a correction already proves both identities. Do
// not change the digest of an in-flight operation, nor infer IDs for an
// ordinary unbound PR by name. The latter must be reviewed by an admin.
func (s *State) initializeBindings() {
	if s.Mode != "live" {
		return
	}
	if s.Bindings == nil {
		s.Bindings = make(pullBindings)
	}
	for id, proof := range s.Proofs {
		if proof.PRID > 0 && proof.RepoID > 0 && s.Pending[id].ExpectedPR > 0 {
			s.Bindings[id] = PullIdentity{proof.RepoID, proof.PRID}
		}
	}
	// A legacy ready checkpoint has never advanced a ref. Its authorization
	// predates the numeric target. Require a fresh review even if an older
	// policy allowed automatic publication. Keep the verified patch intact.
	for _, t := range s.Tasks {
		if t.Number <= 0 || s.Bindings[t.ID].valid() || s.Proofs[t.ID].Stage != "ready" {
			continue
		}
		delete(s.Proofs, t.ID)
		t.Paused = false
		t.ApprovalID = digest([]any{"legacy.review", t.ID, t.JournalDigest, now()})
		t.move("awaiting_approval", "原发布记录缺少数字身份，已撤回旧发布授权。请核对后重新审批或退回补丁")
	}
}

func (e *Engine) unbound(t *Task) bool {
	return e.db.Mode == "live" && t.Number > 0 && !e.db.Bindings[t.ID].valid()
}

func (p PullIdentity) admits(pub forge.Publication, proof forge.PublicationProof) bool {
	if pub.ExpectedPR == 0 {
		return p == (PullIdentity{}) && pub.ExpectedRepoID == 0 && pub.ExpectedPRID == 0
	}
	if !p.valid() {
		return false
	}
	if proof.PRID > 0 && (proof.RepoID != p.RepoID || proof.PRID != p.PRID) {
		return false
	}
	if pub.ExpectedPRID == 0 && pub.ExpectedRepoID == 0 {
		return proof.PRID > 0
	}
	return p.PRID == pub.ExpectedPRID && p.RepoID == pub.ExpectedRepoID
}
