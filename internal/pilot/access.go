package pilot

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxTokens   = 100
	maxAudit    = 500
	tokenPrefix = "fp1_"
)

type AccessEntry struct {
	Username     string `json:"-"` // sessions only, projected explicitly by /access/me
	sessionID    string
	Scope        string     `json:"scope"`
	Repositories []string   `json:"repositories,omitempty"`
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Role         string     `json:"role"`
	Created      time.Time  `json:"created_at"`
	Expires      time.Time  `json:"expires_at"`
	Revoked      *time.Time `json:"revoked_at,omitempty"`
}

type storedToken struct {
	AccessEntry
	Digest string `json:"digest,omitempty"`
}

type AccessEvent struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor_id"`
	Name   string    `json:"name"`
	Role   string    `json:"role"`
	Action string    `json:"action"`
	Target string    `json:"target_id,omitempty"`
}

// The registry is private. Return only the corresponding public projections.
type AccessState struct {
	Users  accountRegistry `json:"users,omitempty"`
	Tokens []storedToken   `json:"tokens"`
	Audit  []AccessEvent   `json:"audit"`
}

var (
	accessID         = regexp.MustCompile(`^[0-9a-f]{24}$`)
	accessDigest     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	auditAction      = regexp.MustCompile(`^[a-z][a-z._-]{0,47}$`)
	accessWriteError = errors.New("无法保存权限或审计记录，请检查数据卷")
)

func validDelegatedRole(role string) bool {
	return role == "viewer" || role == "operator" || role == "approver"
}

func validAccessName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 48 &&
		!strings.Contains(name, tokenPrefix) && strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (a *AccessState) validate() error {
	if a == nil {
		return nil
	}
	if len(a.Tokens) > maxTokens || len(a.Audit) > maxAudit {
		return errors.New("oversized access registry")
	}
	seen := map[string]bool{}
	for _, t := range a.Tokens {
		if !t.validScope() {
			return errors.New("invalid repository grant")
		}
		if !accessID.MatchString(t.ID) || seen[t.ID] || !validDelegatedRole(t.Role) || !validAccessName(t.Name) ||
			t.Created.IsZero() || !t.Expires.After(t.Created) || t.Expires.Sub(t.Created) > 365*24*time.Hour ||
			t.Revoked == nil && !accessDigest.MatchString(t.Digest) || t.Revoked != nil && (t.Revoked.IsZero() || t.Digest != "") {
			return errors.New("invalid delegated token record")
		}
		seen[t.ID] = true
	}
	if err := a.validateAccounts(seen); err != nil {
		return err
	}
	for _, event := range a.Audit {
		if event.At.IsZero() || !validAccessName(event.Name) || !auditAction.MatchString(event.Action) ||
			!event.validAuditTarget() ||
			!(event.Actor == "root" && event.Role == "admin" || accessID.MatchString(event.Actor) && validDelegatedRole(event.Role)) {
			return errors.New("invalid access event")
		}
	}
	return nil
}

func (event AccessEvent) validAuditTarget() bool {
	switch event.Action {
	case "goals.pause", "goals.resume", "goals.prioritize":
		return goalQueueID(event.Target) && (event.Role == "operator" || event.Role == "admin")
	default:
		return event.Target == "" || accessID.MatchString(event.Target)
	}
}

func (e *Engine) AccessList() ([]AccessEntry, []AccessEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entries := []AccessEntry{}
	events := []AccessEvent{}
	if a := e.db.Access; a != nil {
		for _, t := range a.Tokens {
			entries = append(entries, t.clone())
		}
		events = append(events, a.Audit...)
	}
	return entries, events
}

func (e *Engine) AuthenticateToken(raw string) (AccessEntry, bool) {
	if id, ok := accountKeyID(raw, "_s_"); ok {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.fault != nil {
			return AccessEntry{}, false
		}
		sum := sha256.Sum256([]byte(raw))
		return e.sessionActorLocked(id, &sum)
	}
	if len(raw) != len(tokenPrefix)+24+1+43 || !strings.HasPrefix(raw, tokenPrefix) {
		return AccessEntry{}, false
	}
	id, _, ok := strings.Cut(strings.TrimPrefix(raw, tokenPrefix), "_")
	if !ok || !accessID.MatchString(id) {
		return AccessEntry{}, false
	}
	hash := sha256.Sum256([]byte(raw))
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault == nil && e.db.Access != nil {
		for _, record := range e.db.Access.Tokens {
			if record.ID != id || record.Revoked != nil || !now().Before(record.Expires) || !validDelegatedRole(record.Role) {
				continue
			}
			digest, err := hex.DecodeString(record.Digest)
			if err == nil && subtle.ConstantTimeCompare(digest, hash[:]) == 1 {
				return e.deployedEntry(record.AccessEntry), true
			}
		}
	}
	return AccessEntry{}, false
}

func (e *Engine) accessCopy() *AccessState {
	if e.db.Access == nil {
		return &AccessState{}
	}
	a := *e.db.Access
	a.Tokens = slices.Clone(a.Tokens)
	a.Audit = slices.Clone(a.Audit)
	a.Users = slices.Clone(a.Users)
	return &a
}

// One serialized state replacement for mint/revoke and the matching event.
// Never return an issued token until its digest has reached durable storage.
func (e *Engine) saveAccess(a *AccessState, actor AccessEntry, action, target string) error {
	if e.fault != nil {
		return accessWriteError
	}
	a.Audit = append([]AccessEvent{{At: now(), Actor: actor.ID, Role: actor.Role, Name: actor.Name, Action: action, Target: target}}, a.Audit...)
	if len(a.Audit) > maxAudit {
		a.Audit = a.Audit[:maxAudit]
	}
	if err := a.validate(); err != nil {
		return err
	}
	old, oldInbox := e.db.Access, e.db.Inbox
	e.db.Access = a
	e.pruneInboxLocked()
	if e.save() != nil {
		e.db.Access, e.db.Inbox = old, oldInbox
		return accessWriteError
	}
	return nil
}

func (e *Engine) MintToken(name, role string, days int) (string, AccessEntry, error) {
	return e.MintForRepos(name, role, days, nil)
}

func (e *Engine) MintForRepos(name, role string, days int, repositories []string) (string, AccessEntry, error) {
	name = strings.TrimSpace(name)
	if !validAccessName(name) || !validDelegatedRole(role) || days < 1 || days > 365 {
		return "", AccessEntry{}, errors.New("请填写 1–48 字的名称、有效角色和 1–365 天的有效期")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	grant, err := e.repositoryGrant(repositories)
	if err != nil {
		return "", AccessEntry{}, err
	}
	a := e.accessCopy()
	at := now()
	if len(a.Tokens) >= maxTokens {
		// Newest first. Keep inactive entries until a slot is needed.
		for i := len(a.Tokens) - 1; i >= 0; i-- {
			if t := a.Tokens[i]; t.Revoked != nil || !at.Before(t.Expires) {
				a.Tokens = slices.Delete(a.Tokens, i, i+1)
				break
			}
		}
		if len(a.Tokens) >= maxTokens {
			return "", AccessEntry{}, errors.New("最多可保留 100 个有效令牌，请先撤销不用的令牌")
		}
	}
	var id [12]byte
	var secret [32]byte
	rand.Read(id[:])
	rand.Read(secret[:])
	entry := AccessEntry{ID: hex.EncodeToString(id[:]), Name: name, Role: role, Created: at, Expires: at.Add(time.Duration(days) * 24 * time.Hour), Scope: grant.Scope, Repositories: grant.Repositories}
	token := tokenPrefix + entry.ID + "_" + base64.RawURLEncoding.EncodeToString(secret[:])
	sum := sha256.Sum256([]byte(token))
	a.Tokens = append([]storedToken{{AccessEntry: entry, Digest: hex.EncodeToString(sum[:])}}, a.Tokens...)
	if err := e.saveAccess(a, AdminEntry(), "token.create", entry.ID); err != nil {
		return "", AccessEntry{}, err
	}
	return token, entry.clone(), nil
}

func (e *Engine) RevokeToken(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.accessCopy()
	for i, t := range a.Tokens {
		if t.ID != id {
			continue
		}
		if t.Revoked != nil {
			return nil
		}
		at := now()
		a.Tokens[i].Revoked = &at
		a.Tokens[i].Digest = ""
		return e.saveAccess(a, AdminEntry(), "token.revoke", id)
	}
	return errors.New("找不到该访问令牌")
}

func AdminEntry() AccessEntry {
	return AccessEntry{ID: "root", Name: "管理员", Role: "admin", Scope: "all"}
}

// Record the authorization before dispatch, not the success of a later
// business operation. Reads and rejected requests never rewrite the database.
func (e *Engine) AuditAccess(actor AccessEntry, action string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return accessWriteError
	}
	current, ok := e.currentActorLocked(actor)
	if !ok {
		return ErrAccountCredentials
	}
	return e.saveAccess(e.accessCopy(), current, action, "")
}
