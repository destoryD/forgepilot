package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRepositoryGrantPersistence(t *testing.T) {
	c, _ := ReadConfig("")
	c.Data = t.TempDir()
	c.Repos = append(c.Repos, Repo{Name: "demo/private", Base: "main", Paths: []string{"src/"}})
	e := accessDemo(t, c)
	defer func() { e.Close() }()
	for _, bad := range [][]string{{}, {"demo/unknown"}, {"Demo/checkout"}, {""}, {"*"}, {"demo/checkout", "demo/checkout"}} {
		if k, _, err := e.MintForRepos("bad", "operator", 1, bad); err == nil || k != "" {
			t.Fatalf("allowed invalid scope %v", bad)
		}
	}
	grant := []string{"demo/checkout"}
	key, issued, err := e.MintForRepos("ops", "operator", 2, grant)
	if err != nil {
		t.Fatal(err)
	}
	grant[0] = "demo/private"
	issued.Repositories[0] = "demo/private"
	listing, _ := e.AccessList()
	listing[0].Repositories[0] = "demo/private"
	got, ok := e.AuthenticateToken(key)
	if !ok || !got.Restricted() || got.AllowsRepo("demo/private") || !got.AllowsRepo("demo/checkout") {
		t.Fatal("grant aliasing")
	}
	got.Repositories[0] = "demo/private"
	got, ok = e.AuthenticateToken(key)
	if !ok || got.AllowsRepo("demo/private") {
		t.Fatal("identity aliasing")
	}
	if err := e.Create("demo/checkout", "former task", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	c.Repos = c.Repos[1:]
	e = accessDemo(t, c)
	got, ok = e.AuthenticateToken(key)
	if !ok || !got.Restricted() || len(got.Repositories) != 0 || got.AllowsRepo("demo/private") || got.AllowsRepo("demo/checkout") {
		t.Fatal("empty grant acquired rights")
	}
	_, raw, err := e.ViewFor(got, "")
	if err != nil || bytes.Contains(raw, []byte("former task")) || bytes.Contains(raw, []byte("demo/")) {
		t.Fatal("unconfigured history returned", err)
	}
	if err := e.RevokeToken(issued.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.AuthenticateToken(key); ok {
		t.Fatal("revocation failed")
	}
}

func TestRepositoryGrantFiltersNotificationsBeforeLimit(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Repos = append(cfg.Repos, Repo{Name: "demo/hidden", Base: "main", Paths: []string{"checkout/"}})
	e := accessDemo(t, cfg)
	defer e.Close()
	_, viewer, err := e.MintForRepos("watcher", "viewer", 1, []string{"demo/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Create("demo/checkout", "visible event", ""); err != nil {
		t.Fatal(err)
	}
	target := e.db.Tasks[0]
	target.fail("visible event")
	for i := range maxInboxEvents + 1 {
		other := *target
		other.ID = fmt.Sprint("hidden", i)
		other.Repo = "demo/hidden"
		other.Updated = target.Updated.Add(1)
		e.db.Tasks = append(e.db.Tasks, &other)
	}
	events := e.visibleInboxLocked(viewer)
	if len(events) != 1 || events[0].Task != target.ID {
		t.Fatal("hidden tasks displaced visible notifications")
	}
	hidden := e.inboxEventsLocked()[0]
	if _, err = e.UpdateInbox(viewer, InboxChange{Action: "read", IDs: []string{events[0].ID, hidden.ID}}); err == nil {
		t.Fatal("cross-repo acknowledgement accepted")
	}
	if p, err := e.Inbox(viewer); err != nil || len(p.Read) != 0 {
		t.Fatal("partial inbox write")
	}
	if p, err := e.UpdateInbox(viewer, InboxChange{Action: "read", IDs: []string{events[0].ID}}); err != nil || !slices.Equal(p.Read, []string{events[0].ID}) {
		t.Fatal("visible acknowledgement denied", err)
	}
}

func TestMigrationPreservesLegacyGlobalToken(t *testing.T) {
	c, _ := ReadConfig("")
	c.Data = t.TempDir()
	e := accessDemo(t, c)
	key, _, err := e.MintToken("legacy", "viewer", 7)
	if err != nil {
		t.Fatal(err)
	}
	e.db.Schema = 2
	e.db.Access.Tokens[0].Scope = ""
	raw, err := json.Marshal(e.db)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte(`"scope":"",`), nil)
	if bytes.Contains(raw, []byte(`"scope"`)) {
		t.Fatal("legacy fixture has scope")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.Data, "demo.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	e = accessDemo(t, c)
	defer e.Close()
	entry, ok := e.AuthenticateToken(key)
	if !ok || entry.Restricted() || e.db.Schema != stateSchema {
		t.Fatal("legacy scope lost")
	}
	if b, err := os.ReadFile(path + ".v2.bak"); err != nil || !slices.Equal(raw, b) {
		t.Fatal("legacy backup mismatch", err)
	}
	var b map[string]any
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	tok := b["access"].(map[string]any)["tokens"].([]any)[0].(map[string]any)
	for _, malformed := range []struct {
		schema int
		scope  string
		repos  []string
	}{
		{3, "", nil}, {3, "selected", nil}, {3, "unknown", nil}, {3, "selected", []string{}},
		{3, "selected", []string{"*"}}, {3, "all", []string{"demo/checkout"}},
		{3, "selected", []string{"demo/checkout", "demo/checkout"}}, {2, "selected", []string{"demo/checkout"}},
	} {
		b["schema_version"] = malformed.schema
		tok["scope"] = malformed.scope
		tok["repositories"] = malformed.repos
		bad, err := json.Marshal(b)
		if err != nil || CheckState("demo", strings.NewReader(string(bad))) == nil {
			t.Fatalf("unsafe migration: %v", malformed)
		}
	}
}
