package pilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInboxEvents(t *testing.T) {
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	e := &Engine{cfg: Config{Budget: 10}}
	e.db.Day = "2026-01-02"
	e.db.Tasks = []*Task{
		{ID: "task1", Status: "failed", Updated: at, Error: "private failure"},
		{ID: "task2", Status: "merged", Updated: at.Add(time.Minute)},
		{ID: "task3", Status: "pr_open", Updated: at.Add(2 * time.Minute)},
		{ID: "task4", Status: "awaiting_approval", Updated: at.Add(3 * time.Minute)},
		{ID: "task5", Status: "pr_open", Archived: true},
		{ID: "task6", Status: "testing"},
	}
	got := e.inboxEventsLocked()
	if len(got) != 4 || got[0].Kind != "awaiting_approval" || got[1].Kind != "pr_open" || got[2].Kind != "merged" || got[3].Kind != "failed" {
		t.Fatalf("invalid current events: %+v", got)
	}
	msg, _ := json.Marshal(got)
	if strings.Contains(string(msg), "private failure") || strings.Contains(string(msg), "task5") {
		t.Fatal("private fields in projection")
	}
	e.db.Tasks[0].Attempt++
	if e.inboxEventsLocked()[3].ID == got[3].ID {
		t.Fatal("new attempt inherited read state")
	}
	e.db.Paused = true
	e.refreshPauseLocked()
	e.db.Spent = 7
	e.reserved = 1
	low := e.inboxEventsLocked()
	if low[0].Kind != "paused" || low[1].Kind != "budget" {
		t.Fatal("missing system alerts")
	}
	e.reserved = 3
	high := e.inboxEventsLocked()
	if high[1].ID == low[1].ID {
		t.Fatal("budget exhaustion hidden by warning acknowledgment")
	}
	e.db.Day = "2026-01-03"
	if e.inboxEventsLocked()[1].ID == high[1].ID {
		t.Fatal("daily alert did not rotate")
	}
	for i := 0; i < 150; i++ {
		e.db.Tasks = append(e.db.Tasks, &Task{ID: fmt.Sprint(i), Status: "failed", Updated: at.Add(time.Duration(i+1) * time.Hour)})
	}
	e.fault = errors.New("disk failure")
	got = e.inboxEventsLocked()
	if len(got) != maxInboxEvents || got[0].Kind != "storage_fault" || got[1].Kind != "budget" || got[2].Task != "149" {
		t.Fatal("system alerts and recent tasks must survive truncation")
	}
}

func TestInboxIdentityAndPersistence(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e := accessDemo(t, cfg)
	_, viewer, err := e.MintToken("viewer", "viewer", 2)
	if err != nil || e.Pause(true) != nil {
		t.Fatal(err)
	}
	event := e.inboxEventsLocked()[0]
	read := InboxChange{Action: "read", IDs: []string{event.ID}}
	pref, err := e.UpdateInbox(viewer, read)
	if err != nil || len(pref.Read) != 1 {
		t.Fatal(err, pref)
	}
	pref.Read[0] = "alias-test"
	pref, err = e.UpdateInbox(viewer, InboxChange{Action: "mute", Kind: "budget"})
	if err != nil || !slices.Equal(pref.Read, read.IDs) || !slices.Equal(pref.Muted, []string{"budget"}) {
		t.Fatal(err, pref)
	}
	if p, err := e.Inbox(AdminEntry()); err != nil || len(p.Read)+len(p.Muted) != 0 {
		t.Fatal("cross-actor leakage")
	}
	if _, err := e.Inbox(AccessEntry{ID: viewer.ID, Role: "operator"}); !errors.Is(err, ErrInboxIdentity) {
		t.Fatal("wrong role accepted")
	}
	before, _ := e.Changes()
	if _, err = e.UpdateInbox(viewer, read); err != nil {
		t.Fatal(err)
	}
	_, _ = e.Inbox(viewer)
	for _, bad := range []InboxChange{
		{Action: "read"}, {Action: "read", IDs: []string{event.ID, event.ID}}, {Action: "read", IDs: []string{event.ID, "unknown"}},
		{Action: "mute", Kind: "unknown"}, {Action: "unread", IDs: make([]string, maxInboxEvents+1)}, {Action: "reset", Kind: "paused"}, {Action: "invalid"},
	} {
		if _, err = e.UpdateInbox(viewer, bad); err == nil {
			t.Fatalf("invalid update %+v accepted", bad)
		}
	}
	if after, _ := e.Changes(); after != before {
		t.Fatal("read, duplicate, or rejected update notified the event stream")
	}
	payload, _ := e.View()
	if strings.Contains(string(payload), viewer.ID) || strings.Contains(string(payload), `"inbox":`) || strings.Contains(string(payload), `"muted":`) {
		t.Fatal("private inbox returned by state")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = accessDemo(t, cfg)
	defer e.Close()
	p, err := e.Inbox(viewer)
	if err != nil || len(p.Read) != 1 || len(p.Muted) != 1 || p.Read[0] != e.inboxEventsLocked()[0].ID {
		t.Fatal("preferences lost after restart", err)
	}
	if e.Pause(false) != nil || e.Pause(true) != nil || event.ID == e.inboxEventsLocked()[0].ID {
		t.Fatal("separate pauses must generate separate notifications")
	}
	if _, err = e.UpdateInbox(viewer, read); err == nil {
		t.Fatal("stale acknowledgment accepted")
	}
	if err = e.RevokeToken(viewer.ID); err != nil {
		t.Fatal(err)
	}
	if _, exists := e.db.Inbox[viewer.ID]; exists {
		t.Fatal("revoked owner's preferences retained")
	}
	if _, err = e.Inbox(viewer); !errors.Is(err, ErrInboxIdentity) {
		t.Fatal("revocation not enforced on read")
	}
	if _, err = e.UpdateInbox(viewer, InboxChange{Action: "reset"}); !errors.Is(err, ErrInboxIdentity) {
		t.Fatal("revocation not enforced on write")
	}
}

func TestInboxLimitsAndWriteFailure(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e := accessDemo(t, cfg)
	defer e.Close()
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	pause := e.inboxEventsLocked()[0]
	p := InboxPreference{}
	for i := 0; i < maxInboxRead-1; i++ {
		p.Read = append(p.Read, fmt.Sprintf("%032x", i))
	}
	p.Read = append(p.Read, pause.ID)
	e.db.Inbox = map[string]InboxPreference{"root": p}
	e.db.Spent = cfg.Budget
	budget := e.inboxEventsLocked()[1]
	got, err := e.UpdateInbox(AdminEntry(), InboxChange{Action: "read", IDs: []string{budget.ID}})
	if err != nil || len(got.Read) != maxInboxRead || !slices.Contains(got.Read, pause.ID) || !slices.Contains(got.Read, budget.ID) {
		t.Fatal("active acknowledgment dropped", err)
	}
	for _, invalid := range []map[string]InboxPreference{
		{"root": {Muted: []string{"failed", "failed"}}}, {"root": {Read: []string{"invalid"}}}, {"root": {Read: []string{pause.ID, pause.ID}}},
		{"root": {Read: make([]string, maxInboxRead+1)}}, {"unknown": {}},
	} {
		bad := State{Inbox: invalid}
		if bad.validateInbox() == nil {
			t.Fatal("invalid stored inbox accepted")
		}
	}
	_, viewer, err := e.MintToken("expired", "viewer", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.UpdateInbox(viewer, InboxChange{Action: "mute", Kind: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	e.db.Access.Tokens[0].Expires = now().Add(-time.Minute)
	if _, err = e.Inbox(viewer); !errors.Is(err, ErrInboxIdentity) {
		t.Fatal("expired actor accepted")
	}
	_, err = e.UpdateInbox(AdminEntry(), InboxChange{Action: "mute", Kind: "paused"})
	if err != nil || len(e.db.Inbox) != 1 {
		t.Fatal("inactive preferences not removed", err)
	}
	e.path = filepath.Join(cfg.Data, "missing", "demo.json")
	if _, err = e.UpdateInbox(AdminEntry(), InboxChange{Action: "reset"}); !errors.Is(err, ErrInboxStorage) {
		t.Fatal("storage error ignored", err)
	}
	if old, err := e.Inbox(AdminEntry()); err != nil || len(old.Read) != maxInboxRead || len(old.Muted) != 1 {
		t.Fatal("write failure lost prior preferences", err)
	}
}
