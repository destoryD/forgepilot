package pilot

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func accessDemo(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAccessRegistryPersistence(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e := accessDemo(t, cfg)
	raw, entry, err := e.MintToken(" QA 审批组 ", "approver", 14)
	if err != nil || entry.Name != "QA 审批组" || entry.Expires.Sub(entry.Created) != 14*24*time.Hour {
		t.Fatal("mint", err)
	}
	if got, ok := e.AuthenticateToken(raw); !ok || !reflect.DeepEqual(got, entry) {
		t.Fatal("authentication failed")
	}
	altered := raw[:len(raw)-1] + "!"
	for _, bad := range []string{"", altered, raw + " ", entry.ID, e.db.Access.Tokens[0].Digest} {
		if _, ok := e.AuthenticateToken(bad); ok {
			t.Fatal("bad credential accepted")
		}
	}
	if err = e.AuditAccess(entry, "decide"); err != nil {
		t.Fatal(err)
	}
	digest := e.db.Access.Tokens[0].Digest
	payload, err := os.ReadFile(filepath.Join(cfg.Data, "demo.json"))
	if err != nil || strings.Contains(string(payload), raw) || !strings.Contains(string(payload), digest) {
		t.Fatal("unsafe credential persistence", err)
	}
	state, err := e.View()
	if err != nil || strings.Contains(string(state), entry.ID) || strings.Contains(string(state), digest) || strings.Contains(string(state), entry.Name) {
		t.Fatal("private data exposed through state", err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = accessDemo(t, cfg)
	if _, ok := e.AuthenticateToken(raw); !ok {
		t.Fatal("token lost after restart")
	}
	entries, events := e.AccessList()
	out, err := json.Marshal([]any{entries, events})
	if err != nil || len(entries) != 1 || len(events) != 2 || events[0].Actor != entry.ID || events[0].Action != "decide" ||
		events[1].Target != entry.ID || strings.Contains(string(out), raw) || strings.Contains(string(out), digest) {
		t.Fatal("invalid list or audit", err)
	}
	if e.RevokeToken(entry.ID) != nil || e.RevokeToken(entry.ID) != nil || len(e.db.Access.Audit) != 3 {
		t.Fatal("revocation must be idempotent")
	}
	if _, ok := e.AuthenticateToken(raw); ok || e.db.Access.Tokens[0].Digest != "" || e.AuditAccess(entry, "decide") == nil {
		t.Fatal("revoked token active")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = accessDemo(t, cfg)
	defer e.Close()
	if _, ok := e.AuthenticateToken(raw); ok || e.db.Access.Tokens[0].Revoked == nil {
		t.Fatal("revoked token reactivated")
	}
}

func TestAccessRegistryValidationAndFaults(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e := accessDemo(t, cfg)
	defer e.Close()
	for _, bad := range []struct {
		name, role string
		days       int
	}{
		{" ", "operator", 1}, {"name", "admin", 7}, {"name", "unknown", 1}, {"bad\nname", "viewer", 365},
		{"fp1_sample", "viewer", 3}, {strings.Repeat("甲", 49), "viewer", 10}, {"qa", "viewer", 0}, {"qa", "viewer", 366},
	} {
		if raw, _, err := e.MintToken(bad.name, bad.role, bad.days); err == nil || raw != "" {
			t.Error("minted invalid entry", bad)
		}
	}
	raw, entry, err := e.MintToken("Build", "operator", 7)
	if err != nil {
		t.Fatal(err)
	}
	stored := e.db.Access.Tokens[0]
	e.db.Access.Tokens[0].Created = now().Add(-48 * time.Hour)
	e.db.Access.Tokens[0].Expires = now().Add(-24 * time.Hour)
	if _, ok := e.AuthenticateToken(raw); ok || e.AuditAccess(entry, "pause") == nil {
		t.Fatal("expired token usable")
	}
	e.db.Access.Tokens[0] = stored
	e.db.Access.Tokens[0].Role = "admin"
	if e.validateState() == nil {
		t.Fatal("privilege escalation accepted on restore")
	}
	e.db.Access.Tokens[0] = stored
	e.db.Access.Tokens[0].Digest = "raw"
	if e.validateState() == nil {
		t.Fatal("malformed digest accepted on restore")
	}
	e.db.Access.Tokens[0] = stored
	e.path = filepath.Join(cfg.Data, "absent", "demo.json")
	if e.RevokeToken(entry.ID) == nil || e.fault == nil || e.db.Access.Tokens[0].Revoked != nil || len(e.db.Access.Audit) != 1 {
		t.Fatal("failed revoke changed durable registry")
	}
	if _, ok := e.AuthenticateToken(raw); ok {
		t.Fatal("delegation allowed under storage fault")
	}
	if leaked, _, err := e.MintToken("QA", "viewer", 7); !errors.Is(err, accessWriteError) || leaked != "" || len(e.db.Access.Audit) != 1 {
		t.Fatal("issued token when state cannot persist")
	}
	if !errors.Is(e.AuditAccess(AdminEntry(), "settings"), accessWriteError) {
		t.Fatal("unlogged write authorized")
	}
}

func TestAccessRegistryConcurrentRevocationAndAuditBounds(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e := accessDemo(t, cfg)
	defer e.Close()
	raw, entry, err := e.MintToken("Operator", "operator", 10)
	if err != nil {
		t.Fatal(err)
	}
	event := e.db.Access.Audit[0]
	for len(e.db.Access.Audit) < maxAudit {
		e.db.Access.Audit = append(e.db.Access.Audit, event)
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.AuthenticateToken(raw)
			if err := e.RevokeToken(entry.ID); err != nil {
				t.Error(err)
			}
			if _, ok := e.AuthenticateToken(raw); ok {
				t.Error("active after revoke")
			}
		}()
	}
	wg.Wait()
	_, events := e.AccessList()
	if len(events) != maxAudit || events[0].Action != "token.revoke" || events[1].Action != "token.create" {
		t.Fatal("audit retention/idempotency")
	}
}
