package pilot

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxAccounts    = 100
	inviteLifetime = 24 * time.Hour
	passwordScheme = "pbkdf2-sha256-v1"
)

var (
	accountUsername       = regexp.MustCompile(`^[a-z][a-z0-9._-]{2,39}$`)
	accountSalt           = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errStaleAccount       = errors.New("账户已变更或缺少版本，请刷新后再试")
	errUnknownAccount     = errors.New("找不到该账户")
	ErrAccountStorage     = accessWriteError
	ErrAccountBusy        = errors.New("密码验证繁忙，请稍后重试")
	ErrAccountCredentials = errors.New("凭据无效或已过期")
	ErrAccountPassword    = errors.New("请设置 15–128 个字符的新密码，避免控制字符、常见弱口令、重复短串、用户名或 fp1_ 凭据")
)

type AccountInput struct {
	Username     string    `json:"username"`
	Name         string    `json:"name"`
	Role         string    `json:"role"`
	Repositories *[]string `json:"repositories"`
}

// Only this projection is available to the deployment administrator.
type AccountInfo struct {
	Revision        string     `json:"-"` // projected only on administrator endpoints
	ID              string     `json:"id"`
	Username        string     `json:"username"`
	Name            string     `json:"name"`
	Role            string     `json:"role"`
	Scope           string     `json:"scope"`
	Repositories    []string   `json:"repositories,omitempty"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
	Sessions        int        `json:"sessions"`
}

type accountRegistry []storedAccount

// Presence is significant for legacy schemas. Do not decode an explicit
// null into the same nil slice that represents an omitted registry.
func (r *accountRegistry) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("invalid account registry")
	}
	return json.Unmarshal(raw, (*[]storedAccount)(r))
}

// The account ID survives every grant and credential change. Revision binds
// pending password checks to one exact state of this account.
type storedAccount struct {
	ID              string     `json:"id"`
	Username        string     `json:"username"`
	Name            string     `json:"name"`
	Role            string     `json:"role"`
	Scope           string     `json:"scope"`
	Repositories    []string   `json:"repositories,omitempty"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	Revision        uint64     `json:"revision"`
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
	InviteDigest    string     `json:"invite_digest,omitempty"`
	PasswordScheme  string     `json:"password_scheme,omitempty"`
	PasswordDigest  string     `json:"password_digest,omitempty"`
	Salt            string     `json:"salt,omitempty"`
}

func validUsername(s string) bool {
	return accountUsername.MatchString(s) && s != "admin" && s != "root"
}

func (u storedAccount) editTag() string {
	sum := sha256.Sum256([]byte("user/" + u.ID + "/" + strconv.FormatUint(u.Revision, 10)))
	return hex.EncodeToString(sum[:])
}

func (u storedAccount) entry() AccessEntry {
	return AccessEntry{ID: u.ID, Name: u.Name, Username: u.Username, Role: u.Role, Scope: u.Scope, Repositories: u.Repositories, Created: u.CreatedAt}
}

func (u storedAccount) validCredentials() bool {
	noPassword := u.PasswordScheme == "" && u.PasswordDigest == "" && u.Salt == ""
	noInvite := u.InviteDigest == "" && u.InviteExpiresAt == nil
	switch u.Status {
	case "invited":
		return noPassword && accessDigest.MatchString(u.InviteDigest) && u.InviteExpiresAt != nil && u.InviteExpiresAt.Equal(u.UpdatedAt.Add(inviteLifetime))
	case "active":
		return noInvite && u.PasswordScheme == passwordScheme && accessDigest.MatchString(u.PasswordDigest) && accountSalt.MatchString(u.Salt)
	case "disabled":
		return noInvite && noPassword
	}
	return false
}

func (a *AccessState) validateAccounts(ids map[string]bool) error {
	if len(a.Users) > maxAccounts {
		return errors.New("oversized account registry")
	}
	names := make(map[string]bool, len(a.Users))
	for _, u := range a.Users {
		if !accessID.MatchString(u.ID) || ids[u.ID] || !validUsername(u.Username) || names[u.Username] ||
			!validAccessName(u.Name) || !validDelegatedRole(u.Role) || !u.entry().validScope() ||
			u.Revision == 0 || u.CreatedAt.IsZero() || u.UpdatedAt.Before(u.CreatedAt) || !u.validCredentials() {
			return errors.New("invalid account record")
		}
		ids[u.ID], names[u.Username] = true, true
	}
	return nil
}

func (a *AccessState) user(id string) *storedAccount {
	if a != nil {
		for i := range a.Users {
			if a.Users[i].ID == id {
				return &a.Users[i]
			}
		}
	}
	return nil
}

func (e *Engine) accountInfoLocked(u storedAccount, at time.Time) AccountInfo {
	info := AccountInfo{Revision: u.editTag(), ID: u.ID, Username: u.Username, Name: u.Name, Role: u.Role, Scope: u.Scope, Repositories: slices.Clone(u.Repositories), Status: u.Status, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt}
	if u.InviteExpiresAt != nil {
		t := *u.InviteExpiresAt
		info.InviteExpiresAt = &t
	}
	for _, s := range e.accountSessions {
		if s.User == u.ID && s.Revision == u.Revision && at.Before(s.Expires) {
			info.Sessions++
		}
	}
	return info
}

func (e *Engine) AccountList() []AccountInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []AccountInfo{}
	if a := e.db.Access; a != nil {
		at := now()
		for _, u := range a.Users {
			out = append(out, e.accountInfoLocked(u, at))
		}
	}
	return out
}

func (e *Engine) accountGrant(p AccountInput) (AccessEntry, error) {
	if !validAccessName(p.Name) || !validDelegatedRole(p.Role) {
		return AccessEntry{}, errors.New("请填写 1–48 字的名称和有效委派角色")
	}
	if p.Repositories == nil {
		return e.repositoryGrant(nil)
	}
	if len(*p.Repositories) == 0 {
		return AccessEntry{}, errors.New("请至少选择一个授权仓库")
	}
	return e.repositoryGrant(*p.Repositories)
}

func accountID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func accountKey(id, kind string) string {
	var b [32]byte
	rand.Read(b[:])
	return tokenPrefix + id + kind + base64.RawURLEncoding.EncodeToString(b[:])
}

func accountKeyID(raw, kind string) (string, bool) {
	const end = len(tokenPrefix) + 24
	if len(raw) != end+len(kind)+43 || !strings.HasPrefix(raw, tokenPrefix) || !strings.HasPrefix(raw[end:], kind) {
		return "", false
	}
	id := raw[len(tokenPrefix):end]
	return id, accessID.MatchString(id)
}

func (u *storedAccount) clearCredentials() {
	u.InviteDigest, u.InviteExpiresAt = "", nil
	u.PasswordScheme, u.PasswordDigest, u.Salt = "", "", ""
}

func (u *storedAccount) invite() string {
	u.clearCredentials()
	u.Status = "invited"
	code := accountKey(u.ID, "_i_")
	sum := sha256.Sum256([]byte(code))
	expires := u.UpdatedAt.Add(inviteLifetime)
	u.InviteDigest, u.InviteExpiresAt = hex.EncodeToString(sum[:]), &expires
	return code
}

// Save the registry and audit together before disclosing any new credential.
// All mutations replace repository slices and expiry pointers, never editing
// the previous registry's backing data during a potentially failing save.
func (e *Engine) saveAccountLocked(a *AccessState, u *storedAccount, actor AccessEntry, action string) error {
	if err := e.saveAccess(a, actor, action, u.ID); err != nil {
		return ErrAccountStorage
	}
	e.dropSessionsLocked(u.ID, "")
	return nil
}

func (e *Engine) InviteAccount(p AccountInput) (string, AccountInfo, error) {
	if !validUsername(p.Username) {
		return "", AccountInfo{}, errors.New("用户名应为 3–40 位小写字母、数字、点、下划线或连字符，以小写字母开头，不可使用保留名称")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	p.Name = strings.TrimSpace(p.Name)
	grant, err := e.accountGrant(p)
	if err != nil {
		return "", AccountInfo{}, err
	}
	a := e.accessCopy()
	if len(a.Users) >= maxAccounts {
		return "", AccountInfo{}, errors.New("最多可保留 100 个账户，含停用账户")
	}
	for _, u := range a.Users {
		if u.Username == p.Username {
			return "", AccountInfo{}, errors.New("该用户名已存在")
		}
	}
	at := now()
	u := storedAccount{ID: accountID(), Username: p.Username, Name: p.Name, Role: p.Role, Scope: grant.Scope, Repositories: grant.Repositories, CreatedAt: at, UpdatedAt: at, Revision: 1}
	code := u.invite()
	a.Users = append([]storedAccount{u}, a.Users...)
	if err := e.saveAccountLocked(a, &u, AdminEntry(), "account.invite"); err != nil {
		return "", AccountInfo{}, err
	}
	return code, e.accountInfoLocked(u, at), nil
}

func (e *Engine) UpdateAccount(id, revision string, p AccountInput) (AccountInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.accessCopy()
	u := a.user(id)
	if u == nil {
		return AccountInfo{}, errUnknownAccount
	}
	if u.editTag() != revision {
		return AccountInfo{}, errStaleAccount
	}
	if u.Status != "active" {
		return AccountInfo{}, errors.New("仅可编辑已激活的账户，请先激活或重置邀请")
	}
	if p.Username != "" && p.Username != u.Username {
		return AccountInfo{}, errors.New("用户名不能更改")
	}
	p.Name = strings.TrimSpace(p.Name)
	grant, err := e.accountGrant(p)
	if err != nil {
		return AccountInfo{}, err
	}
	if p.Name == u.Name && p.Role == u.Role && grant.Scope == u.Scope && slices.Equal(grant.Repositories, u.Repositories) {
		return e.accountInfoLocked(*u, now()), nil
	}
	u.Name, u.Role, u.Scope, u.Repositories = p.Name, p.Role, grant.Scope, grant.Repositories
	u.Revision++
	u.UpdatedAt = now()
	if err := e.saveAccountLocked(a, u, AdminEntry(), "account.update"); err != nil {
		return AccountInfo{}, err
	}
	return e.accountInfoLocked(*u, now()), nil
}

func (e *Engine) ResetAccount(id, revision string) (string, AccountInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.accessCopy()
	u := a.user(id)
	if u == nil {
		return "", AccountInfo{}, errUnknownAccount
	}
	if u.editTag() != revision {
		return "", AccountInfo{}, errStaleAccount
	}
	u.Revision++
	u.UpdatedAt = now()
	code := u.invite()
	if err := e.saveAccountLocked(a, u, AdminEntry(), "account.reset"); err != nil {
		return "", AccountInfo{}, err
	}
	return code, e.accountInfoLocked(*u, now()), nil
}

func (e *Engine) DisableAccount(id, revision string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.accessCopy()
	u := a.user(id)
	if u == nil {
		return errUnknownAccount
	}
	if u.editTag() != revision {
		return errStaleAccount
	}
	if u.Status == "disabled" {
		return nil
	}
	u.Revision++
	u.UpdatedAt = now()
	u.Status = "disabled"
	u.clearCredentials()
	return e.saveAccountLocked(a, u, AdminEntry(), "account.disable")
}
