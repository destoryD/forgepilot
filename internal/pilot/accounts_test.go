package pilot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	testPhrase    = "  细雨落在桂花树上 星光照进长廊  "
	changedPhrase = "a mossy terrace under cold clear skies"
)

func accountInput() AccountInput {
	return AccountInput{Username: "casey.ops-8", Name: "巡检小组", Role: "operator", Repositories: &[]string{"demo/checkout"}}
}

func activateFixture(t *testing.T, e *Engine) (string, AccountInfo) {
	t.Helper()
	code, user, err := e.InviteAccount(accountInput())
	if err != nil {
		t.Fatal(err)
	}
	if err = e.ActivateAccount(code, testPhrase); err != nil {
		t.Fatal(err)
	}
	return code, user
}

func loginFixture(t *testing.T, e *Engine, password string) (string, AccessEntry) {
	t.Helper()
	raw, a, err := e.LoginAccount(accountInput().Username, password)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := accountKeyID(raw, "_s_"); !ok || id == a.ID || !a.IsSession() || a.Username != accountInput().Username ||
		!a.Expires.After(now().Add(sessionLifetime-time.Minute)) || a.Expires.After(now().Add(sessionLifetime)) {
		t.Fatal("invalid session lifetime or identity")
	}
	if got, ok := e.AuthenticateToken(raw); !ok || !reflect.DeepEqual(a, got) {
		t.Fatal("session not authenticated")
	}
	return raw, a
}

func failedLogin(t *testing.T, e *Engine, name, password string) {
	t.Helper()
	raw, a, err := e.LoginAccount(name, password)
	if raw != "" || a.ID != "" || !errors.Is(err, ErrAccountCredentials) {
		t.Fatal("unsafe failed login", err)
	}
}

func TestAccountInviteActivationAndPersistence(t *testing.T) {
	e := offline(t)
	if len(e.AccountList()) != 0 {
		t.Fatal("unexpected account")
	}
	p := accountInput()
	code, invited, err := e.InviteAccount(p)
	if err != nil || invited.Status != "invited" || invited.Scope != "selected" || invited.InviteExpiresAt.Sub(invited.CreatedAt) != 24*time.Hour {
		t.Fatal("invalid invitation", err)
	}
	if id, ok := accountKeyID(code, "_i_"); !ok || id != invited.ID || len(code) != 74 {
		t.Fatal("invalid code")
	}
	id := invited.ID
	invitationHash := e.db.Access.user(id).InviteDigest
	if _, ok := e.AuthenticateToken(code); ok {
		t.Fatal("invitation accepted as bearer")
	}
	if _, err = e.UpdateAccount(id, e.AccountList()[0].Revision, accountInput()); err == nil {
		t.Fatal("edited outstanding invitation")
	}
	if again, _, err := e.InviteAccount(p); err == nil || again != "" {
		t.Fatal("duplicate invitation")
	}
	(*p.Repositories)[0] = "demo/other"
	invited.Repositories[0] = "demo/hidden"
	*invited.InviteExpiresAt = time.Time{}
	if e.AccountList()[0].Repositories[0] != "demo/checkout" || e.AccountList()[0].InviteExpiresAt.IsZero() {
		t.Fatal("mutable projection")
	}
	if err = e.ActivateAccount(code, "short"); !errors.Is(err, ErrAccountPassword) {
		t.Fatal(err)
	}
	for _, bad := range []string{code + "!", strings.Replace(code, "_i_", "_s_", 1), invitationHash, code[:len(code)-1] + "!"} {
		if !errors.Is(e.ActivateAccount(bad, testPhrase), ErrAccountCredentials) {
			t.Fatal("bad invitation accepted")
		}
	}
	prior, err := os.ReadFile(e.path)
	if err != nil || bytes.Contains(prior, []byte(code)) || !bytes.Contains(prior, []byte(invitationHash)) {
		t.Fatal("invalid invitation storage", err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	next := accessDemo(t, e.defaults)
	if err = next.ActivateAccount(code, testPhrase); err != nil {
		t.Fatal(err)
	}
	if err = next.ActivateAccount(code, testPhrase); !errors.Is(err, ErrAccountCredentials) {
		t.Fatal("reused invitation", err)
	}
	raw, a := loginFixture(t, next, testPhrase)
	if a.ID != id || !a.Restricted() || !a.AllowsRepo("demo/checkout") || a.AllowsRepo("demo/other") {
		t.Fatal("invalid actor")
	}
	if err = next.AuditAccess(a, "scan"); err != nil {
		t.Fatal(err)
	}
	if _, err = next.UpdateInbox(a, InboxChange{Action: "mute", Kind: "budget"}); err != nil {
		t.Fatal(err)
	}
	token, tokenEntry, err := next.MintToken("值班", "approver", 2)
	if err != nil || next.RevokeToken(tokenEntry.ID) != nil {
		t.Fatal(err)
	}
	u := next.db.Access.user(id)
	if u == nil || u.Status != "active" || u.InviteDigest != "" || u.InviteExpiresAt != nil || !u.validCredentials() {
		t.Fatal("activation not saved")
	}
	digest := sha256.Sum256([]byte(raw))
	payload, err := os.ReadFile(next.path)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{raw, hex.EncodeToString(digest[:]), a.sessionID, code, invitationHash, testPhrase, token}
	for _, secret := range secrets {
		if bytes.Contains(payload, []byte(secret)) {
			t.Fatal("private material persisted")
		}
	}
	tokens, events := next.AccessList()
	if len(events) != 6 || events[2].Actor != id || events[2].Action != "scan" || events[3].Action != "account.login" ||
		events[4].Action != "account.activate" || events[5].Action != "account.invite" || events[5].Actor != "root" {
		t.Fatal("authorization audit")
	}
	for _, event := range events[3:] {
		if event.Target != id {
			t.Fatal("missing account target")
		}
	}
	projection, _ := json.Marshal([]any{a, next.AccountList(), tokens, events})
	for _, secret := range append(secrets, u.Salt, u.PasswordDigest, "password_scheme", "invite_digest", "revision") {
		if bytes.Contains(projection, []byte(secret)) {
			t.Fatal("private projection")
		}
	}
	for _, view := range []string{"full", "summary", "report"} {
		out, err := next.StateView(a, view, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{a.Name, a.ID, a.Username, "users", u.Salt, u.PasswordDigest, raw} {
			if bytes.Contains(out.Body, []byte(secret)) {
				t.Fatalf("%s exposed private identity", view)
			}
		}
	}
	if err = next.Close(); err != nil {
		t.Fatal(err)
	}
	restored := accessDemo(t, e.defaults)
	defer restored.Close()
	if _, ok := restored.AuthenticateToken(raw); ok || restored.AccountList()[0].Sessions != 0 {
		t.Fatal("restored session")
	}
	if err = restored.AuditAccess(a, "scan"); err == nil {
		t.Fatal("old session authorized")
	}
	_, a2 := loginFixture(t, restored, testPhrase)
	pref, err := restored.Inbox(a2)
	if err != nil || a2.ID != id || !slices.Equal(pref.Muted, []string{"budget"}) {
		t.Fatal("lost stable inbox owner", err)
	}
	failedLogin(t, restored, a.Username, strings.TrimSpace(testPhrase))
	failedLogin(t, restored, "not-present", testPhrase)
}

func TestAccountPolicyAndStorageLimits(t *testing.T) {
	e := offline(t)
	for _, username := range []string{"", "ab", "root", "admin", "x y", "Abc", "_guest", "建造者", strings.Repeat("a", 41)} {
		p := accountInput()
		p.Username = username
		if code, _, err := e.InviteAccount(p); err == nil || code != "" {
			t.Fatal("invalid account accepted")
		}
	}
	for _, repos := range [][]string{nil, {}, {"demo/checkout", "demo/checkout"}, {"*"}, {"demo/other"}} {
		p := accountInput()
		p.Repositories = &repos
		if code, _, err := e.InviteAccount(p); err == nil || code != "" {
			t.Fatal("invalid repositories accepted")
		}
	}
	for _, role := range []string{"", "admin", "operator "} {
		p := accountInput()
		p.Role = role
		if code, _, err := e.InviteAccount(p); err == nil || code != "" {
			t.Fatal("invalid role accepted")
		}
	}
	p := accountInput()
	for _, bad := range []string{"", "123456789012345", "Password-lots-of-digits", "Casey.Ops-8 is my name", "abababababababab", "qwerty qwerty qwerty", strings.Repeat("测", 15), strings.Repeat(" ", 26), changedPhrase + "\x00", strings.Repeat("水", 129), "fourteen chars"} {
		if validAccountPassword(p.Username, bad) {
			t.Fatal("weak password accepted")
		}
	}
	for _, good := range []string{testPhrase, changedPhrase, "灯火映在水面时一只小船缓缓靠岸", strings.Repeat("蓝色流星穿过长廊照亮河面", 10)} {
		if !validAccountPassword(p.Username, good) {
			t.Fatal("strong passphrase rejected")
		}
	}
	p.Repositories = nil
	code, info, err := e.InviteAccount(p)
	if err != nil || info.Scope != "all" {
		t.Fatal("global account", err)
	}
	u := e.db.Access.user(info.ID)
	u.UpdatedAt = now().Add(-25 * time.Hour)
	u.CreatedAt = u.UpdatedAt
	expiry := u.UpdatedAt.Add(inviteLifetime)
	u.InviteExpiresAt = &expiry
	if !errors.Is(e.ActivateAccount(code, testPhrase), ErrAccountCredentials) {
		t.Fatal("expired invitation accepted")
	}
	for i := 1; i < maxAccounts; i++ {
		copy := *u
		copy.ID = fmt.Sprintf("%024x", i)
		copy.Username = fmt.Sprintf("invite%d", i)
		e.db.Access.Users = append(e.db.Access.Users, copy)
	}
	p.Username = "extra"
	if code, _, err := e.InviteAccount(p); err == nil || code != "" {
		t.Fatal("unbounded accounts")
	}
}

func TestAccountFaultNoCredentialDelivery(t *testing.T) {
	e := offline(t)
	_, user := activateFixture(t, e)
	raw, _ := loginFixture(t, e, testPhrase)
	previous := digest(e.db.Access)
	e.path = filepath.Join(t.TempDir(), "missing", "state.json")
	if code, _, err := e.ResetAccount(user.ID, e.AccountList()[0].Revision); !errors.Is(err, ErrAccountStorage) || code != "" {
		t.Fatal("reset on bad storage", err)
	}
	if _, ok := e.AuthenticateToken(raw); ok || e.fault == nil || digest(e.db.Access) != previous {
		t.Fatal("partial account reset under fault")
	}
	if key, _, err := e.LoginAccount(user.Username, testPhrase); !errors.Is(err, ErrAccountStorage) || key != "" {
		t.Fatal("faulted login")
	}
	f := offline(t)
	f.path = e.path
	if entry, _, err := f.InviteAccount(accountInput()); !errors.Is(err, ErrAccountStorage) || entry != "" || len(f.AccountList()) > 0 {
		t.Fatal("returned unsaved invitation", err)
	}
}
