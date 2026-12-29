package pilot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"
)

const (
	maxInboxEvents = 100
	maxInboxRead   = 200
)

// Only this projection is shared with dashboard readers. It contains references
// to already visible task records, never the owner's private read state.
type InboxEvent struct {
	ID   string    `json:"id"`
	Kind string    `json:"kind"`
	Task string    `json:"task_id,omitempty"`
	Time time.Time `json:"time,omitzero"`
}

type InboxPreference struct {
	Muted []string `json:"muted"`
	Read  []string `json:"read"`
}

type InboxChange struct {
	Action string   `json:"action"`
	Kind   string   `json:"kind,omitempty"`
	IDs    []string `json:"ids,omitempty"`
}

var (
	inboxKinds       = []string{"paused", "storage_fault", "budget", "awaiting_approval", "failed", "pr_open", "merged"}
	ErrInboxIdentity = errors.New("访问令牌已失效")
	ErrInboxStorage  = errors.New("无法保存通知设置，请检查数据卷")
	errInboxChange   = errors.New("通知操作或事件标识无效")
)

func newInboxEvent(kind, key string, at time.Time) InboxEvent {
	sum := sha256.Sum256([]byte(kind + "\x00" + key + "\x00" + at.UTC().Format(time.RFC3339Nano)))
	return InboxEvent{Kind: kind, ID: hex.EncodeToString(sum[:16]), Time: at}
}

// Called before the existing atomic state replacement, without a second write.
// A new pause after resuming must not inherit the previous acknowledgment.
func (e *Engine) refreshPauseLocked() {
	if !e.db.Paused {
		e.db.InboxPausedAt = time.Time{}
	} else if e.db.InboxPausedAt.IsZero() {
		e.db.InboxPausedAt = now()
	}
}

func (e *Engine) inboxEventsLocked() []InboxEvent {
	return e.visibleInboxLocked(AdminEntry())
}

func (e *Engine) visibleInboxLocked(actor AccessEntry) []InboxEvent {
	result := make([]InboxEvent, 0, maxInboxEvents)
	if e.fault != nil {
		result = append(result, newInboxEvent("storage_fault", "", time.Time{}))
	} else if e.db.Paused {
		result = append(result, newInboxEvent("paused", "", e.db.InboxPausedAt))
	}
	if spent := e.db.Spent + e.reserved; e.cfg.Budget > 0 && spent >= .8*e.cfg.Budget {
		level := "80"
		if spent >= e.cfg.Budget {
			level = "100"
		}
		result = append(result, newInboxEvent("budget", e.db.Day+"/"+level, time.Time{}))
	}

	var active []*Task
	for _, t := range e.db.Tasks {
		if t.Archived || !actor.AllowsRepo(t.Repo) {
			continue
		}
		switch t.Status {
		case "awaiting_approval", "failed", "pr_open", "merged":
			active = append(active, t)
		}
	}
	slices.SortStableFunc(active, func(a, b *Task) int { return b.Updated.Compare(a.Updated) })
	for _, t := range active {
		if len(result) >= maxInboxEvents {
			break
		}
		event := newInboxEvent(t.Status, t.ID+"/"+strconv.Itoa(t.Attempt), t.Updated)
		event.Task = t.ID
		result = append(result, event)
	}
	return result
}

func validInboxPreference(p InboxPreference) bool {
	if len(p.Muted) > len(inboxKinds) || len(p.Read) > maxInboxRead {
		return false
	}
	seen := make(map[string]bool)
	for _, kind := range p.Muted {
		if !slices.Contains(inboxKinds, kind) || seen[kind] {
			return false
		}
		seen[kind] = true
	}
	for _, id := range p.Read {
		if len(id) != 32 || seen[id] {
			return false
		}
		b, err := hex.DecodeString(id)
		if err != nil || hex.EncodeToString(b) != id {
			return false
		}
		seen[id] = true
	}
	return true
}

func (s *State) validateInbox() error {
	owners := map[string]bool{"root": true}
	if s.Access != nil {
		for _, user := range s.Access.Users {
			if user.Status == "active" {
				owners[user.ID] = true
			}
		}
		for _, entry := range s.Access.Tokens {
			if entry.Revoked == nil {
				owners[entry.ID] = true
			}
		}
	}
	for id, p := range s.Inbox {
		if !owners[id] || !validInboxPreference(p) {
			return errors.New("invalid inbox preference or owner")
		}
	}
	return nil
}

// Build a fresh map so saveAccess and preference updates can roll back the
// entire replacement on write failure without mutating the previous snapshot.
func (e *Engine) pruneInboxLocked() {
	if len(e.db.Inbox) == 0 {
		return
	}
	allowed := map[string]bool{"root": true}
	if e.db.Access != nil {
		at := now()
		for _, user := range e.db.Access.Users {
			if user.Status == "active" {
				allowed[user.ID] = true
			}
		}
		for _, entry := range e.db.Access.Tokens {
			if entry.Revoked == nil && at.Before(entry.Expires) {
				allowed[entry.ID] = true
			}
		}
	}
	old := e.db.Inbox
	for id := range old {
		if !allowed[id] {
			e.db.Inbox = maps.Clone(old)
			maps.DeleteFunc(e.db.Inbox, func(id string, _ InboxPreference) bool { return !allowed[id] })
			return
		}
	}
}

func (e *Engine) inboxActorLocked(actor AccessEntry) bool {
	_, ok := e.currentActorLocked(actor)
	return ok && (actor.ID == "root" || e.fault == nil)
}

func cloneInbox(p InboxPreference) InboxPreference {
	return InboxPreference{Muted: append([]string{}, p.Muted...), Read: append([]string{}, p.Read...)}
}

func (e *Engine) Inbox(actor AccessEntry) (InboxPreference, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.inboxActorLocked(actor) {
		return InboxPreference{}, ErrInboxIdentity
	}
	return cloneInbox(e.db.Inbox[actor.ID]), nil
}

func (e *Engine) changeInboxLocked(actor AccessEntry, p *InboxPreference, change InboxChange) error {
	switch change.Action {
	case "mute", "unmute":
		if len(change.IDs) > 0 || !slices.Contains(inboxKinds, change.Kind) {
			return errInboxChange
		}
		if change.Action == "mute" {
			if !slices.Contains(p.Muted, change.Kind) {
				p.Muted = append(p.Muted, change.Kind)
			}
		} else {
			p.Muted = slices.DeleteFunc(p.Muted, func(kind string) bool { return kind == change.Kind })
		}
	case "read", "unread":
		if len(change.IDs) == 0 || len(change.IDs) > maxInboxEvents || change.Kind != "" {
			return errInboxChange
		}
		e.day()
		current := make(map[string]bool)
		for _, event := range e.visibleInboxLocked(actor) {
			current[event.ID] = true
		}
		seen := make(map[string]bool)
		var add []string
		for _, id := range change.IDs {
			if seen[id] {
				return errInboxChange
			}
			if !current[id] {
				return errors.New("通知已变化，请刷新后重试")
			}
			seen[id] = true
			if change.Action == "read" && !slices.Contains(p.Read, id) {
				add = append(add, id)
			}
		}
		if change.Action == "unread" {
			p.Read = slices.DeleteFunc(p.Read, func(id string) bool { return seen[id] })
		} else if len(add) > 0 {
			p.Read = append(add, p.Read...)
			if len(p.Read) > maxInboxRead {
				// Preserve every visible acknowledgment, even when an old
				// item remains current as new notifications arrive.
				slices.SortStableFunc(p.Read, func(a, b string) int {
					if current[a] == current[b] {
						return 0
					}
					if current[a] {
						return -1
					}
					return 1
				})
				p.Read = p.Read[:maxInboxRead]
			}
		}
	case "reset":
		if len(change.IDs) > 0 || change.Kind != "" {
			return errInboxChange
		}
		*p = InboxPreference{}
	default:
		return errInboxChange
	}
	return nil
}

func (e *Engine) UpdateInbox(actor AccessEntry, change InboxChange) (InboxPreference, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.inboxActorLocked(actor) {
		return InboxPreference{}, ErrInboxIdentity
	}
	if e.fault != nil {
		return InboxPreference{}, ErrInboxStorage
	}
	old := e.db.Inbox
	before := old[actor.ID]
	next := cloneInbox(before)
	if err := e.changeInboxLocked(actor, &next, change); err != nil {
		return InboxPreference{}, err
	}
	if slices.Equal(before.Read, next.Read) && slices.Equal(before.Muted, next.Muted) {
		return cloneInbox(before), nil
	}
	e.db.Inbox = maps.Clone(old)
	if len(next.Read)+len(next.Muted) == 0 {
		delete(e.db.Inbox, actor.ID)
	} else {
		if e.db.Inbox == nil {
			e.db.Inbox = make(map[string]InboxPreference)
		}
		e.db.Inbox[actor.ID] = next
	}
	e.pruneInboxLocked()
	if e.save() != nil {
		e.db.Inbox = old
		return InboxPreference{}, ErrInboxStorage
	}
	return cloneInbox(next), nil
}
