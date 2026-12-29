package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAccountSessionBoundsExpiryAndLogout(t *testing.T) {
	e := offline(t)
	_, user := activateFixture(t, e)
	_, delegate, err := e.MintToken("独立访问", "operator", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []AccessEntry{AdminEntry(), delegate} {
		if a.IsSession() || e.LogoutAccount(a, true) == nil || e.ChangeAccountPassword(a, testPhrase, changedPhrase) == nil {
			t.Fatal("non-session account management")
		}
	}
	var raw []string
	var actors []AccessEntry
	for range maxAccountSessions + 1 {
		session, a := loginFixture(t, e, testPhrase)
		raw = append(raw, session)
		actors = append(actors, a)
	}
	if len(e.accountSessions) != 5 || e.AccountList()[0].Sessions != 5 {
		t.Fatal("session count not bounded")
	}
	for i, key := range raw {
		if _, ok := e.AuthenticateToken(key); ok != (i != 0) {
			t.Fatal("wrong session evicted")
		}
	}
	for _, bad := range []string{raw[1] + "!", raw[1][:len(raw[1])-1] + "!", strings.Replace(raw[1], "_s_", "_i_", 1), raw[1][:28] + raw[1][31:]} {
		if _, ok := e.AuthenticateToken(bad); ok {
			t.Fatal("credential format confusion")
		}
	}
	e.accountSessions[0].Expires = now().Add(-time.Second)
	if _, ok := e.AuthenticateToken(raw[1]); ok || e.AccountList()[0].Sessions != 4 {
		t.Fatal("expired session remained valid")
	}
	tag, ch := e.Changes()
	if err := e.LogoutAccount(actors[2], false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("logout did not wake event subscribers")
	}
	if next, _ := e.Changes(); next == tag {
		t.Fatal("logout did not advance SSE tag")
	}
	if _, ok := e.AuthenticateToken(raw[2]); ok || e.AccountList()[0].Sessions != 3 {
		t.Fatal("logout scope")
	}
	if _, ok := e.AuthenticateToken(raw[3]); !ok {
		t.Fatal("unrelated session lost")
	}
	for _, prior := range actors[:3] {
		if err := e.AuditAccess(prior, "scan"); err == nil {
			t.Fatal("stale audit")
		}
		if _, err := e.BulkTasks(prior, manualBatch("stale bulk"), false); !errors.Is(err, ErrBulkForbidden) {
			t.Fatal("stale bulk")
		}
		if _, err := e.Inbox(prior); !errors.Is(err, ErrInboxIdentity) {
			t.Fatal("stale inbox")
		}
		if !errors.Is(e.LogoutAccount(prior, true), ErrAccountCredentials) {
			t.Fatal("stale logout")
		}
	}
	if err = e.LogoutAccount(actors[3], true); err != nil || len(e.accountSessions) != 0 {
		t.Fatal("logout all", err)
	}
	for _, key := range raw {
		if _, ok := e.AuthenticateToken(key); ok {
			t.Fatal("surviving session")
		}
	}
	if len(e.AccountList()) != 1 || e.AccountList()[0].ID != user.ID || e.AccountList()[0].Status != "active" {
		t.Fatal("logout removed account")
	}
}

func TestAccountCredentialAndGrantChanges(t *testing.T) {
	e := offline(t)
	_, info := activateFixture(t, e)
	first, a := loginFixture(t, e, testPhrase)
	second, b := loginFixture(t, e, testPhrase)
	if err := e.ChangeAccountPassword(a, testPhrase, "weak"); !errors.Is(err, ErrAccountPassword) {
		t.Fatal(err)
	}
	if err := e.ChangeAccountPassword(a, "incorrect", changedPhrase); !errors.Is(err, ErrAccountCredentials) {
		t.Fatal(err)
	}
	salt := e.db.Access.user(a.ID).Salt
	if err := e.ChangeAccountPassword(a, testPhrase, changedPhrase); err != nil || salt == e.db.Access.user(a.ID).Salt {
		t.Fatal("password not rotated", err)
	}
	for _, key := range []string{first, second} {
		if _, ok := e.AuthenticateToken(key); ok {
			t.Fatal("old session authenticated")
		}
	}
	if _, err := e.Inbox(b); err == nil {
		t.Fatal("old session read inbox")
	}
	failedLogin(t, e, a.Username, testPhrase)
	raw, actor := loginFixture(t, e, changedPhrase)
	req := manualBatch("review queue")
	created, err := e.BulkTasks(actor, req, false)
	if err != nil || created.Created != 1 {
		t.Fatal("operator failed", err)
	}
	if _, err = e.UpdateInbox(actor, InboxChange{Action: "mute", Kind: "paused"}); err != nil {
		t.Fatal(err)
	}
	p := accountInput()
	p.Username = "different"
	if _, err = e.UpdateAccount(actor.ID, e.AccountList()[0].Revision, p); err == nil {
		t.Fatal("renamed stable username")
	}
	p.Username = ""
	p.Role = "approver"
	p.Name = "审批组"
	p.Repositories = nil
	result, err := e.UpdateAccount(actor.ID, e.AccountList()[0].Revision, p)
	if err != nil || result.Sessions != 0 || result.Scope != "all" || result.Username != actor.Username || result.Name != p.Name {
		t.Fatal("grant update", err)
	}
	if _, ok := e.AuthenticateToken(raw); ok || e.AuditAccess(actor, "scan") == nil {
		t.Fatal("operator remained authorized")
	}
	_, approver := loginFixture(t, e, changedPhrase)
	if approver.ID != info.ID || approver.Restricted() || approver.Role != "approver" {
		t.Fatal("invalid updated actor")
	}
	if _, err = e.BulkTasks(approver, req, false); !errors.Is(err, ErrBulkForbidden) {
		t.Fatal("approver replay", err)
	}
	p = accountInput()
	if _, err = e.UpdateAccount(actor.ID, e.AccountList()[0].Revision, p); err != nil {
		t.Fatal(err)
	}
	_, op := loginFixture(t, e, changedPhrase)
	replay, err := e.BulkTasks(op, req, false)
	if err != nil || !replay.Replayed || replay.BatchID != created.BatchID {
		t.Fatal("replay wrong account", err)
	}
	forged := op
	forged.Scope = "all"
	if _, err = e.BulkTasks(forged, req, false); !errors.Is(err, ErrBulkForbidden) {
		t.Fatal("forged grant")
	}
	forbidden := manualBatch("permitted", "other")
	forbidden.Items[1].Repo = "demo/private"
	if _, err = e.BulkTasks(op, forbidden, false); !errors.Is(err, ErrBulkForbidden) {
		t.Fatal("mixed scope accepted")
	}
	if err = e.DisableAccount(actor.ID, e.AccountList()[0].Revision); err != nil || e.AccountList()[0].Status != "disabled" || len(e.accountSessions) > 0 || len(e.db.Inbox) > 0 {
		t.Fatal("disable", err)
	}
	if u := e.db.Access.user(actor.ID); !u.validCredentials() || u.PasswordDigest != "" || u.Salt != "" || u.InviteExpiresAt != nil {
		t.Fatal("disabled credentials retained")
	}
	if _, err = e.UpdateAccount(actor.ID, e.AccountList()[0].Revision, p); err == nil {
		t.Fatal("edited disabled user")
	}
	failedLogin(t, e, actor.Username, changedPhrase)
	old, _, err := e.ResetAccount(actor.ID, e.AccountList()[0].Revision)
	if err != nil {
		t.Fatal(err)
	}
	current, invite, err := e.ResetAccount(actor.ID, e.AccountList()[0].Revision)
	if err != nil || old == current || invite.Status != "invited" || invite.ID != info.ID {
		t.Fatal("invitation not rotated", err)
	}
	if !errors.Is(e.ActivateAccount(old, testPhrase), ErrAccountCredentials) {
		t.Fatal("old invite accepted")
	}
	if err = e.ActivateAccount(current, testPhrase); err != nil {
		t.Fatal(err)
	}
	raw, _ = loginFixture(t, e, testPhrase)
	if _, _, err = e.ResetAccount(actor.ID, e.AccountList()[0].Revision); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.AuthenticateToken(raw); ok {
		t.Fatal("active session survived reset")
	}
	failedLogin(t, e, actor.Username, testPhrase)
}

func TestAccountKDFConcurrencyAndRevocation(t *testing.T) {
	e := offline(t)
	code, info, err := e.InviteAccount(accountInput())
	if err != nil {
		t.Fatal(err)
	}
	if cap(e.accountKDF) != 2 {
		t.Fatal("unbounded KDF")
	}
	e.accountKDF <- struct{}{}
	e.accountKDF <- struct{}{}
	if _, _, err := e.LoginAccount("not-present", testPhrase); !errors.Is(err, ErrAccountBusy) {
		t.Fatal("missing-user bypassed KDF gate")
	}
	if err := e.ActivateAccount(code, testPhrase); !errors.Is(err, ErrAccountBusy) {
		t.Fatal("activation bypassed KDF gate")
	}
	<-e.accountKDF
	<-e.accountKDF
	activated := make(chan error, 2)
	for range 2 {
		go func() { activated <- e.ActivateAccount(code, testPhrase) }()
	}
	x, y := <-activated, <-activated
	if !(x == nil && errors.Is(y, ErrAccountCredentials) || y == nil && errors.Is(x, ErrAccountCredentials)) {
		t.Fatal("invitation redeemed twice", x, y)
	}

	// Wait for a computation to begin; no actor lock is held by the KDF.
	// Even if the login wins the race, its session must not survive reset.
	type result struct {
		raw string
		err error
	}
	ch := make(chan result, 1)
	go func() { raw, _, err := e.LoginAccount(info.Username, testPhrase); ch <- result{raw, err} }()
	deadline := time.Now().Add(5 * time.Second)
	for len(ch) == 0 && len(e.accountKDF) == 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if _, _, err = e.ResetAccount(info.ID, e.AccountList()[0].Revision); err != nil {
		t.Fatal(err)
	}
	login := <-ch
	if login.err != nil && !errors.Is(login.err, ErrAccountCredentials) {
		t.Fatal(login.err)
	}
	if _, ok := e.AuthenticateToken(login.raw); ok || len(e.accountSessions) != 0 || e.AccountList()[0].Status != "invited" {
		t.Fatal("reset lost to stale login")
	}
}

func TestAccountSchemaValidationAndV4Upgrade(t *testing.T) {
	e := offline(t)
	tok, delegated, err := e.MintForRepos("operator", "operator", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.UpdateInbox(delegated, InboxChange{Action: "mute", Kind: "budget"}); err != nil {
		t.Fatal(err)
	}
	e.db.Schema = 4
	old, err := json.Marshal(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(e.path, old, 0600); err != nil {
		t.Fatal(err)
	}
	next := accessDemo(t, e.defaults)
	defer next.Close()
	copy, err := os.ReadFile(next.path + ".v4.bak")
	if err != nil || !bytes.Equal(copy, old) || next.db.Schema != stateSchema || stateSchema < 5 || len(next.AccountList()) > 0 {
		t.Fatal("invalid v4 upgrade", err)
	}
	got, ok := next.AuthenticateToken(tok)
	pref, err := next.Inbox(got)
	if !ok || err != nil || !slices.Equal(pref.Muted, []string{"budget"}) {
		t.Fatal("lost delegated identity", err)
	}
	_, user := activateFixture(t, next)
	if err = next.validateState(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*storedAccount){
		func(u *storedAccount) { u.ID = delegated.ID }, func(u *storedAccount) { u.ID = "root" }, func(u *storedAccount) { u.Role = "admin" },
		func(u *storedAccount) { u.Scope = "all" }, func(u *storedAccount) { u.Username = "admin" }, func(u *storedAccount) { u.Name = "" },
		func(u *storedAccount) { u.Status = "disabled" }, func(u *storedAccount) { u.InviteDigest = u.PasswordDigest },
		func(u *storedAccount) { u.Salt = "short" }, func(u *storedAccount) { u.PasswordDigest = "" }, func(u *storedAccount) { u.PasswordScheme = "unknown" },
		func(u *storedAccount) { u.Revision = 0 }, func(u *storedAccount) { u.UpdatedAt = time.Time{} },
	} {
		state := next.db
		state.Access = next.accessCopy()
		mutate(state.Access.user(user.ID))
		raw, _ := json.Marshal(state)
		if CheckState("demo", bytes.NewReader(raw)) == nil {
			t.Fatal("invalid account accepted")
		}
	}
	for _, users := range []string{"null", "[]", "[{}]"} {
		if CheckState("demo", strings.NewReader(`{"mode":"demo","schema_version":4,"access":{"users":`+users+`}}`)) == nil {
			t.Fatal("accepted accounts in legacy state")
		}
	}
	if CheckState("demo", strings.NewReader(`{"mode":"demo","schema_version":5,"access":{"users":null}}`)) == nil {
		t.Fatal("accepted null account registry")
	}
	next.db.Schema = 4
	if next.validateState() == nil {
		t.Fatal("accepted legacy downgrade")
	}
}

func TestAccountSelectionAfterRepoRemoval(t *testing.T) {
	e := offline(t)
	activateFixture(t, e)
	c := e.defaults
	c.Repos = []Repo{{Name: "demo/other", Base: "main", Paths: []string{"src/"}}}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next := accessDemo(t, c)
	defer next.Close()
	_, a := loginFixture(t, next, testPhrase)
	if !a.Restricted() || len(a.Repositories) != 0 || a.AllowsRepo("demo/checkout") || a.AllowsRepo("demo/other") {
		t.Fatal("lost repository constraint")
	}
	if _, err := next.BulkTasks(a, manualBatch("forbidden"), true); !errors.Is(err, ErrBulkForbidden) {
		t.Fatal("removed repository allowed")
	}
}
