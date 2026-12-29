package pilot

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Use folding for the blocklist only. The KDF always receives the exact
// supplied password, including spaces and Unicode spelling.
func validPasswordLength(password string) bool {
	if !utf8.ValidString(password) || len(password) > 128*utf8.UTFMax ||
		strings.IndexFunc(password, unicode.IsControl) >= 0 {
		return false
	}
	n := utf8.RuneCountInString(password)
	return n >= 15 && n <= 128
}

func validAccountPassword(username, password string) bool {
	if !validPasswordLength(password) {
		return false
	}
	plain := strings.ToLower(strings.TrimSpace(password))
	if plain == "" || strings.Contains(plain, tokenPrefix) || strings.Contains(plain, username) {
		return false
	}
	compact := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsDigit(r) || unicode.IsLetter(r) {
				return r
			}
			return -1
		}, s)
	}
	key, name := compact(plain), compact(username)
	if len(name) >= 3 && strings.Contains(key, name) {
		return false
	}
	for _, common := range []string{"password", "passw0rd", "qwerty", "12345678", "87654321", "abcdefgh", "letmein", "iloveyou", "admin123", "welcome123", "changeme", "p@ssword", "默认密码", "初始密码"} {
		if strings.Contains(key, common) || strings.Contains(plain, common) {
			return false
		}
	}
	// Short repeating sequences, including single-symbol runs.
	text := []rune(plain)
	for length := 1; length <= min(len(text)/2, 8); length++ {
		repeated := true
		for i := length; i < len(text); i++ {
			if text[i] != text[i%length] {
				repeated = false
				break
			}
		}
		if repeated {
			return false
		}
	}
	return true
}

// Every expensive operation takes a bounded slot and runs outside e.mu.
// Snapshot and recheck under the lock so reset, grant changes, revocation
// and concurrent activations take precedence over a stale password result.
func (e *Engine) beginPasswordCheck() error {
	select {
	case e.accountKDF <- struct{}{}:
		return nil
	default:
		return ErrAccountBusy
	}
}
func (e *Engine) endPasswordCheck() { <-e.accountKDF }

func deriveAccountPassword(password string, salt []byte) ([]byte, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, 600000, sha256.Size)
	if err != nil {
		return nil, ErrAccountStorage
	}
	return key, nil
}

func verifyAccountPassword(u storedAccount, password string) (bool, error) {
	// Unknown usernames and inactive accounts still perform one full KDF.
	var salt [16]byte
	var want [sha256.Size]byte
	if len(u.Salt) == 2*len(salt) && len(u.PasswordDigest) == 2*len(want) {
		_, _ = hex.Decode(salt[:], []byte(u.Salt))
		_, _ = hex.Decode(want[:], []byte(u.PasswordDigest))
	}
	got, err := deriveAccountPassword(password, salt[:])
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want[:]) == 1 && validPasswordLength(password) &&
		u.Status == "active" && u.PasswordScheme == passwordScheme, nil
}

func setAccountPassword(u *storedAccount, password string) error {
	var salt [16]byte
	rand.Read(salt[:])
	key, err := deriveAccountPassword(password, salt[:])
	if err != nil {
		return err
	}
	u.clearCredentials()
	u.Status = "active"
	u.Salt = hex.EncodeToString(salt[:])
	u.PasswordScheme = passwordScheme
	u.PasswordDigest = hex.EncodeToString(key)
	u.Revision++
	return nil
}

func (u storedAccount) sameLogin(current *storedAccount) bool {
	return current != nil && current.Status == "active" && u.ID == current.ID && u.Revision == current.Revision &&
		u.Salt == current.Salt && u.PasswordScheme == current.PasswordScheme &&
		subtle.ConstantTimeCompare([]byte(u.PasswordDigest), []byte(current.PasswordDigest)) == 1
}

func (u *storedAccount) acceptsInvite(code string) bool {
	if u == nil || u.Status != "invited" || u.InviteExpiresAt == nil || !now().Before(*u.InviteExpiresAt) {
		return false
	}
	sum := sha256.Sum256([]byte(code))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(u.InviteDigest)) == 1
}

func (e *Engine) ActivateAccount(code, password string) error {
	id, ok := accountKeyID(code, "_i_")
	if !ok {
		return ErrAccountCredentials
	}
	e.mu.Lock()
	if e.fault != nil {
		e.mu.Unlock()
		return ErrAccountStorage
	}
	user := e.db.Access.user(id)
	if !user.acceptsInvite(code) {
		e.mu.Unlock()
		return ErrAccountCredentials
	}
	next := *user
	e.mu.Unlock()
	if !validAccountPassword(next.Username, password) {
		return ErrAccountPassword
	}
	if err := e.beginPasswordCheck(); err != nil {
		return err
	}
	defer e.endPasswordCheck()
	if err := setAccountPassword(&next, password); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return ErrAccountStorage
	}
	a := e.accessCopy()
	current := a.user(id)
	if !current.acceptsInvite(code) || current.Revision+1 != next.Revision {
		return ErrAccountCredentials
	}
	next.UpdatedAt = now()
	*current = next
	return e.saveAccountLocked(a, current, current.entry(), "account.activate")
}

func (e *Engine) LoginAccount(username, password string) (string, AccessEntry, error) {
	var snapshot storedAccount
	e.mu.Lock()
	if e.fault != nil {
		e.mu.Unlock()
		return "", AccessEntry{}, ErrAccountStorage
	}
	if a := e.db.Access; a != nil {
		for _, u := range a.Users {
			if u.Username == username && u.Status == "active" {
				snapshot = u
			}
		}
	}
	e.mu.Unlock()
	if err := e.beginPasswordCheck(); err != nil {
		return "", AccessEntry{}, err
	}
	defer e.endPasswordCheck()
	ok, err := verifyAccountPassword(snapshot, password)
	if err != nil {
		return "", AccessEntry{}, err
	}
	if !ok {
		return "", AccessEntry{}, ErrAccountCredentials
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return "", AccessEntry{}, ErrAccountStorage
	}
	current := e.db.Access.user(snapshot.ID)
	if !snapshot.sameLogin(current) {
		return "", AccessEntry{}, ErrAccountCredentials
	}
	return e.newSessionLocked(*current)
}

func (e *Engine) ChangeAccountPassword(actor AccessEntry, current, password string) error {
	e.mu.Lock()
	if e.fault != nil {
		e.mu.Unlock()
		return ErrAccountStorage
	}
	a, ok := e.currentActorLocked(actor)
	if !ok || !a.IsSession() {
		e.mu.Unlock()
		return ErrAccountCredentials
	}
	snapshot := *e.db.Access.user(a.ID)
	e.mu.Unlock()
	if !validAccountPassword(snapshot.Username, password) {
		return ErrAccountPassword
	}
	if err := e.beginPasswordCheck(); err != nil {
		return err
	}
	defer e.endPasswordCheck()
	verified, err := verifyAccountPassword(snapshot, current)
	if err != nil {
		return err
	}
	if !verified {
		return ErrAccountCredentials
	}
	if subtle.ConstantTimeCompare([]byte(current), []byte(password)) == 1 {
		return ErrAccountPassword
	}
	next := snapshot
	if err := setAccountPassword(&next, password); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fault != nil {
		return ErrAccountStorage
	}
	state := e.accessCopy()
	user := state.user(snapshot.ID)
	if _, ok := e.currentActorLocked(actor); !ok || !snapshot.sameLogin(user) {
		return ErrAccountCredentials
	}
	next.UpdatedAt = now()
	*user = next
	return e.saveAccountLocked(state, user, a, "account.password")
}
