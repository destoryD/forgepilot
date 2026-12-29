package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
)

const fixtureRoot = "offline-deployment-key"

func accountServer(t *testing.T, root string) (*pilot.Engine, http.Handler, *bytes.Buffer) {
	t.Helper()
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	logs := new(bytes.Buffer)
	logger, err := observability.New(observability.Control, "json", "debug", logs)
	if err != nil {
		t.Fatal(err)
	}
	return e, loggedHandler(logger, e, root), logs
}

func accountHTTP(t *testing.T, h http.Handler, token, path, body string, want int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Request-ID") == "" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("%s %s returned %d want %d or unsafe headers", method, path, w.Code, want)
	}
	if want == 429 && w.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry-after")
	}
	return w.Body.String()
}

func TestAccountHTTP(t *testing.T) {
	e, h, logs := accountServer(t, fixtureRoot)
	const pw = "autumn meadow \u2600 over quiet water"
	const next = "rising mist through cedar trees"
	call := func(token, path, body string, want int) string {
		t.Helper()
		return accountHTTP(t, h, token, path, body, want)
	}
	const grant = `{"username":"reader-19","name":"合规检查席","role":"viewer","repositories":["demo/checkout"]}`
	var created struct {
		User   managedAccount `json:"user"`
		Invite string         `json:"invite_code"`
	}
	issue := call(fixtureRoot, "v1/users", grant, 200)
	if json.Unmarshal([]byte(issue), &created) != nil || created.User.ID == "" || created.User.EditTag != e.AccountList()[0].Revision || len(created.User.EditTag) != 64 || created.User.Status != "invited" || created.Invite == "" || strings.Contains(issue, "digest") {
		t.Fatal("bad invite")
	}
	path := "users/" + created.User.ID + "/"
	versioned := func(body string) string {
		rev := e.AccountList()[0].Revision
		if body == "{}" {
			return fmt.Sprintf(`{"revision":%q}`, rev)
		}
		return fmt.Sprintf(`{"revision":%q,`, rev) + body[1:]
	}
	call(fixtureRoot, "users", grant, 409)
	stale := versioned("{}")
	call(fixtureRoot, path+"update", versioned(grant), 409)
	call(fixtureRoot, path+"update", grant, 409)
	call(created.Invite, "access/me", "", 401)
	activate := func(code, p string, want int) {
		t.Helper()
		call("", "auth/activate", fmt.Sprintf(`{"invite_code":%q,"password":%q}`, code, p), want)
	}
	activate(created.Invite, "short", 409)
	activate(created.Invite, created.Invite, 409)
	activate(created.Invite, pw, 200)
	activate(created.Invite, pw, 401)
	for _, a := range []string{"update", "reset", "disable"} {
		body := stale
		if a == "update" {
			body = stale[:len(stale)-1] + "," + grant[1:]
		}
		call(fixtureRoot, path+a, body, 409)
	}
	login := func(p string, want int) string {
		t.Helper()
		body := call("", "v1/auth/login", fmt.Sprintf(`{"username":"reader-19","password":%q}`, p), want)
		var result struct {
			Session string    `json:"session"`
			Expires time.Time `json:"expires_at"`
		}
		if json.Unmarshal([]byte(body), &result) != nil || (result.Session != "") != (want == 200) || want == 200 && !result.Expires.After(time.Now()) {
			t.Fatal("session or expiry mismatch")
		}
		return result.Session
	}
	login("wrong", 401)
	one := login(pw, 200)
	two := login(pw, 200)
	if one == two {
		t.Fatal("session replayed")
	}
	me := call(one, "access/me", "", 200)
	for _, part := range []string{`"username":"reader-19"`, `"session":true`, `"scope":"selected"`, `"repositories":["demo/checkout"]`, `"role":"viewer"`, created.User.ID} {
		if !strings.Contains(me, part) {
			t.Fatal("missing session detail", part)
		}
	}
	for _, p := range []string{"users", "v1/access", "settings", "metrics", "logs"} {
		call(one, p, "", 403)
	}
	for _, p := range []string{"users", path + "update", path + "reset", path + "disable", "tasks", "pause"} {
		call(one, p, "{}", 403)
	}
	call(one, "inbox", "", 200)
	call(one, "v1/auth/logout", "{}", 200)
	call(one, "access/me", "", 401)
	call(two, "access/me", "", 200)
	call(two, "auth/password", fmt.Sprintf(`{"current_password":"bad","password":%q}`, next), 409)
	call(two, "auth/password", fmt.Sprintf(`{"current_password":%q,"password":%q}`, pw, next), 200)
	call(two, "access/me", "", 401)
	login(pw, 401)
	three := login(next, 200)
	call(fixtureRoot, path+"update", `{"name":"合规检查席","role":"operator"}`, 400)
	call(fixtureRoot, path+"update", versioned(strings.Replace(grant, "viewer", "operator", 1)), 200)
	call(three, "access/me", "", 401)
	four := login(next, 200)
	call(four, "tasks", `{"repo":"demo/other","title":"ungranted"}`, 403)
	call(four, "tasks", `{"repo":"demo/checkout","title":"inspection"}`, 200)
	five := login(next, 200)
	call(four, "v1/auth/logout", `{"all":true}`, 200)
	call(four, "access/me", "", 401)
	call(five, "access/me", "", 401)
	call(fixtureRoot, path+"update", versioned(`{"name":"合规检查席","role":"approver","scope":"all"}`), 200)
	newest := login(next, 200)
	if !strings.Contains(call(newest, "access/me", "", 200), `"scope":"all"`) {
		t.Fatal("explicit grant did not apply")
	}
	admin := call(fixtureRoot, "users", "", 200)
	if !strings.Contains(admin, `"sessions":1`) {
		t.Fatal("missing session count")
	}
	state := call(newest, "state", "", 200)
	if strings.Contains(state, "reader-19") || strings.Contains(state, created.User.ID) {
		t.Fatal("account in dashboard")
	}
	var reset struct {
		Invite string `json:"invite_code"`
	}
	if json.Unmarshal([]byte(call(fixtureRoot, path+"reset", versioned("{}"), 200)), &reset) != nil || reset.Invite == created.Invite || reset.Invite == "" {
		t.Fatal("reset invite")
	}
	call(newest, "access/me", "", 401)
	login(next, 401)
	call(fixtureRoot, path+"disable", versioned("{}"), 200)
	activate(reset.Invite, next, 401)
	audit := call(fixtureRoot, "access", "", 200)
	if !strings.Contains(audit, "account.logout_all") || !strings.Contains(audit, "account.disable") || e.AccountList()[0].Status != "disabled" {
		t.Fatal("account audit or status missing")
	}
	for _, s := range []string{pw, next, fixtureRoot, one, two, three, four, five, newest, created.Invite, reset.Invite, "invite_digest", "password_digest", "password_scheme", `"salt"`} {
		if strings.Contains(logs.String()+admin+state+audit+me, s) {
			t.Fatal("credential disclosed")
		}
	}
	for _, s := range []string{"reader-19", "合规检查席", created.User.ID} {
		if strings.Contains(logs.String(), s) {
			t.Fatal("personal data in request logs")
		}
	}
}
func TestAccountHTTPRestrictions(t *testing.T) {
	_, local, _ := accountServer(t, "")
	for _, path := range []string{"auth/login", "auth/activate", "users"} {
		accountHTTP(t, local, "", path, "{}", 409)
	}
	accountHTTP(t, local, "", "users", "", 409)
	e, h, _ := accountServer(t, fixtureRoot)
	for _, path := range []string{"auth/logout", "auth/password", "users", "auth/login/", "v1/users/unknown/reset"} {
		accountHTTP(t, h, "", path, "{}", 401)
	}
	for _, path := range []string{"auth/login", "v1/auth/activate"} {
		accountHTTP(t, h, "", path, "", 401)
		accountHTTP(t, h, fixtureRoot, path, "{}", 400)
		accountHTTP(t, h, "", path, `{"password":"abc","Password":"abc"}`, 400)
		accountHTTP(t, h, "", path, strings.Repeat(" ", 4096)+"{}", 413)
		r := httptest.NewRequest("POST", "http://localhost/api/"+path, strings.NewReader("{}"))
		r.Header.Set("Origin", "https://unrelated.invalid")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("foreign origin")
		}
	}
	token, _, err := e.MintToken("测试", "operator", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{fixtureRoot, token} {
		accountHTTP(t, h, actor, "auth/password", "{}", 403)
		accountHTTP(t, h, actor, "auth/logout", "{}", 403)
	}
	for _, tail := range []string{`"repositories":[]`, `"repositories":null`, `"repositories":{}`, `"scope":"all","repositories":["demo/checkout"]`, `"scope":"selected"`, `"scope":"*"`, `"password":"ignore"`} {
		accountHTTP(t, h, fixtureRoot, "users", `{"username":"u-test","role":"viewer","name":"ops",`+tail+"}", 400)
	}
	accountHTTP(t, h, fixtureRoot, "users", `{"username":"alice","name":"`+fixtureRoot+`","role":"viewer"}`, 400)
	accountHTTP(t, h, fixtureRoot, "users", `{"username":"alice","name":"A","role":"viewer"}`, 400)
	accountHTTP(t, h, fixtureRoot, "users", `{"username":"alice","name":"A","scope":"all","role":"admin"}`, 409)
	if len(e.AccountList()) != 0 {
		t.Fatal("unsafe grant created")
	}
}

func TestAccountLoginLimits(t *testing.T) {
	_, h, _ := accountServer(t, fixtureRoot)
	for i := 0; i < 20; i++ {
		accountHTTP(t, h, "", "v1/auth/activate", "{}", 401)
	}
	accountHTTP(t, h, "", "auth/login", "{}", 429)
	accountHTTP(t, h, fixtureRoot, "users", "", 200)
	// Pre-fill the account bucket without doing ten expensive KDFs.
	limits := newRequestLimits()
	mux := http.NewServeMux()
	userRoutes(mux, nil, fixtureRoot, limits)
	digest := sha256.Sum256([]byte("disabled"))
	for i := 0; i < 10; i++ {
		if !limits.allow(httptest.NewRecorder(), limits.passwords, "account:"+string(digest[:]), 10, true) {
			t.Fatal("early limit")
		}
	}
	for _, peer := range []string{"192.0.2.7:8080", "192.0.2.8:8081"} {
		r := httptest.NewRequest("POST", "http://localhost/api/auth/login", strings.NewReader(`{"username":"disabled"}`))
		r.RemoteAddr = peer
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 429 || w.Header().Get("Retry-After") == "" {
			t.Fatal("missing account throttle")
		}
	}
}

func TestAccountRevocationClosesEventStream(t *testing.T) {
	e, h, _ := accountServer(t, fixtureRoot)
	code, user, err := e.InviteAccount(pilot.AccountInput{Username: "regression", Name: "QA", Role: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	const pw = "silver heron across the open river"
	if err := e.ActivateAccount(code, pw); err != nil {
		t.Fatal(err)
	}
	token, _, err := e.LoginAccount(user.Username, pw)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	body, writer := io.Pipe()
	defer body.Close()
	w := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), writer: writer, ready: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { _ = body.CloseWithError(ctx.Err()) })
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); defer writer.Close(); h.ServeHTTP(w, req) }()
	select {
	case <-w.ready:
	case <-ctx.Done():
		t.Fatal("stream failed")
	}
	if err := e.DisableAccount(user.ID, e.AccountList()[0].Revision); err != nil {
		t.Fatal(err)
	}
	stream, err := io.ReadAll(body)
	<-done
	if err != nil || !bytes.HasPrefix(stream, []byte("event: state\n")) || !bytes.HasSuffix(stream, []byte("event: expired\ndata: logout\n\n")) || bytes.Count(stream, []byte("event:")) != 2 {
		t.Fatal("stream not closed after revocation", err)
	}
}
