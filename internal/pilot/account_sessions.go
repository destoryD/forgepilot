package pilot

import (
	"crypto/sha256"
	"crypto/subtle"
	"slices"
	"time"
)

const (
	maxAccountSessions = 5
	sessionLifetime    = 8 * time.Hour
)

type accountSession struct {
	ID, User string
	Revision uint64
	Digest   [sha256.Size]byte
	Expires  time.Time
}

func (a AccessEntry) IsSession() bool { return a.sessionID != "" }

// Intersect only the public copy with the deployment. Removing a repository
// must hide old history, including when the intersection becomes empty.
func (e *Engine) deployedEntry(a AccessEntry) AccessEntry {
	entry := a.clone()
	entry.Repositories = slices.DeleteFunc(entry.Repositories, func(name string) bool {
		_, ok := e.cfg.repo(name)
		return !ok
	})
	return entry
}

// A supplied digest authenticates an HTTP request. With no digest this
// rechecks a private session ID that was bound to an actor at authentication.
func (e *Engine) sessionActorLocked(id string, sum *[sha256.Size]byte) (AccessEntry, bool) {
	for _, s := range e.accountSessions {
		if s.ID != id {
			continue
		}
		if sum != nil && subtle.ConstantTimeCompare(s.Digest[:], sum[:]) != 1 || !now().Before(s.Expires) {
			break
		}
		u := e.db.Access.user(s.User)
		if u == nil || u.Status != "active" || u.Revision != s.Revision || !validDelegatedRole(u.Role) {
			break
		}
		a := e.deployedEntry(u.entry())
		a.sessionID, a.Expires = s.ID, s.Expires
		return a, true
	}
	return AccessEntry{}, false
}

// Re-check the original credential, not just the stable user ID. An actor
// from one revoked session cannot borrow another session of the same user.
func (e *Engine) currentActorLocked(a AccessEntry) (AccessEntry, bool) {
	if a.IsSession() {
		current, ok := e.sessionActorLocked(a.sessionID, nil)
		return current, ok && current.ID == a.ID && current.Role == a.Role && current.Scope == a.Scope &&
			current.Username == a.Username && slices.Equal(current.Repositories, a.Repositories)
	}
	if a.ID == "root" && a.Role == "admin" && !a.Restricted() {
		return AdminEntry(), true
	}
	if e.db.Access != nil && validDelegatedRole(a.Role) {
		for _, t := range e.db.Access.Tokens {
			if t.ID == a.ID && t.Role == a.Role && t.Revoked == nil && now().Before(t.Expires) {
				current := e.deployedEntry(t.AccessEntry)
				return current, current.Scope == a.Scope && slices.Equal(current.Repositories, a.Repositories)
			}
		}
	}
	return AccessEntry{}, false
}

// Expired entries are ignored on all reads. Successful mutations prune the
// slice, bounding it by the maximum number of accounts times five.
func (e *Engine) dropSessionsLocked(user, id string) {
	at := now()
	e.accountSessions = slices.DeleteFunc(e.accountSessions, func(s accountSession) bool {
		return !at.Before(s.Expires) || s.User == user && (id == "" || s.ID == id)
	})
}

func (e *Engine) newSessionLocked(u storedAccount) (string, AccessEntry, error) {
	a := e.deployedEntry(u.entry())
	id := accountID()
	raw := accountKey(id, "_s_")
	if err := e.saveAccess(e.accessCopy(), a, "account.login", u.ID); err != nil {
		return "", AccessEntry{}, ErrAccountStorage
	}
	e.dropSessionsLocked("", "")
	oldest, count := -1, 0
	for i, s := range e.accountSessions {
		if s.User == u.ID {
			if count == 0 {
				oldest = i
			}
			count++
		}
	}
	if count >= maxAccountSessions {
		e.accountSessions = slices.Delete(e.accountSessions, oldest, oldest+1)
	}
	a.sessionID, a.Expires = id, now().Add(sessionLifetime)
	e.accountSessions = append(e.accountSessions, accountSession{ID: id, User: u.ID, Revision: u.Revision, Digest: sha256.Sum256([]byte(raw)), Expires: a.Expires})
	return raw, a, nil
}

func (e *Engine) LogoutAccount(actor AccessEntry, all bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return ErrAccountStorage
	}
	a, ok := e.currentActorLocked(actor)
	if !ok || !a.IsSession() {
		return ErrAccountCredentials
	}
	state := e.accessCopy()
	if all {
		// Invalidate pending logins that started before the user revoked all
		// sessions, including those still computing a password verifier.
		u := state.user(a.ID)
		u.Revision++
		u.UpdatedAt = now()
		return e.saveAccountLocked(state, u, a, "account.logout_all")
	}
	if err := e.saveAccess(state, a, "account.logout", a.ID); err != nil {
		return ErrAccountStorage
	}
	e.dropSessionsLocked(a.ID, a.sessionID)
	return nil
}
