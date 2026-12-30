package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func scanReceiptFixture(count int) State {
	r := scanReceipt{Key: digest("original-key"), Request: digest("original-body"), BatchID: digest("batch")[:24], TaskIDs: make([]string, count)}
	s := State{Schema: 10, Mode: "demo", ScanReceipts: scanReceipts{r}}
	for i := range count {
		t := &Task{Repo: "demo/checkout", Base: "main", Max: 3, Status: "queued", Title: "private scan title", Source: "todo"}
		if i == 0 {
			t.Source, t.IssueNumber = "issue", 1
		} else {
			t.PathInfo.Origin = []string{"checkout/limit.go"}
		}
		t.Key = (candidate{repo: t.Repo, source: t.Source, key: strconv.Itoa(i + 1)}).taskKey()
		t.ID = scanTaskID(r, i, t.Repo, t.Source, t.Key)
		r.TaskIDs[i], t.Branch = t.ID, "forgepilot/"+t.ID
		s.Tasks = append(s.Tasks, t)
	}
	return s
}

func TestScanReceiptRestartReplayAndPrivacy(t *testing.T) {
	s := scanReceiptFixture(2)
	r := s.ScanReceipts[0]
	raw, err := json.Marshal(s)
	if err != nil || CheckState("demo", bytes.NewReader(raw)) != nil {
		t.Fatal("invalid fixture", err)
	}
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg.Data, "demo.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Action(r.TaskIDs[1], "cancel"); err != nil {
		e.Close()
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, view := range []string{"full", "summary", "report"} {
		got, err := e.StateView(AdminEntry(), view, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"scan_receipts", r.Key, r.Request, r.BatchID} {
			if bytes.Contains(got.Body, []byte(secret)) {
				t.Fatal("private receipt in", view)
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	before := digest(e.db)
	repo := s.Tasks[0].Repo
	miss, found, err := e.replayScanLocked(digest("new-key"), r.Request, repo, "")
	if err != nil || found || miss.TaskIDs != nil {
		t.Fatal("missing receipt treated as a hit")
	}
	if v, ok, err := e.replayScanLocked(r.Key, digest("another-body"), repo, ""); !ok || v.TaskIDs != nil ||
		err == nil || errors.Is(err, ErrBulkUnavailable) || strings.Contains(err.Error(), r.Request) {
		t.Fatal("changed request did not return a private conflict")
	}
	got, found, err := e.replayScanLocked(r.Key, r.Request, repo, "")
	if !found || err != nil || got.BatchID != r.BatchID || !slices.Equal(got.TaskIDs, r.TaskIDs) {
		t.Fatal("missing original selection after cancellation and restart", err)
	}
	got.TaskIDs[0] = "modified"
	if digest(e.db) != before {
		t.Fatal("replay mutated the receipt or queue")
	}
	deny := func(repo, source string) {
		t.Helper()
		v, found, err := e.replayScanLocked(r.Key, r.Request, repo, source)
		if !found || !errors.Is(err, ErrBulkUnavailable) || v.TaskIDs != nil || v.BatchID != "" {
			t.Fatal("unverifiable selection returned task identifiers")
		}
	}
	deny("other/repo", "")
	deny(repo, "issue")
	e.cfg.Disabled = []string{repo}
	deny(repo, "")
	e.cfg.Disabled = nil
	e.cfg.Repos[0].ExcludePaths = []string{"checkout/limit.go"}
	deny(repo, "")
	e.cfg.Repos[0].ExcludePaths = nil
	e.db.Tasks = e.db.Tasks[:1]
	deny(repo, "")
}

func TestScanReceiptValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*State)
	}{
		{"schema", func(s *State) { s.Schema = 9 }},
		{"key", func(s *State) { s.ScanReceipts[0].Key = strings.Repeat("G", 64) }},
		{"request", func(s *State) { s.ScanReceipts[0].Request = digest("different") }},
		{"batch", func(s *State) { s.ScanReceipts[0].BatchID = "abc" }},
		{"empty", func(s *State) { s.ScanReceipts[0].TaskIDs = nil }},
		{"repeated", func(s *State) { s.ScanReceipts = append(s.ScanReceipts, s.ScanReceipts[0]) }},
		{"order", func(s *State) { slices.Reverse(s.ScanReceipts[0].TaskIDs) }},
		{"truncated", func(s *State) { s.ScanReceipts[0].TaskIDs = s.ScanReceipts[0].TaskIDs[:1] }},
		{"dangling", func(s *State) { s.Tasks = s.Tasks[:1] }},
		{"source", func(s *State) { s.Tasks[1].Source = "duplicate" }},
		{"issue key", func(s *State) { s.Tasks[0].IssueNumber++ }},
		{"unexpected issue", func(s *State) { s.Tasks[1].IssueNumber = 123 }},
		{"task key", func(s *State) { s.Tasks[1].Key = s.Tasks[0].Key }},
		{"repository", func(s *State) { s.Tasks[0].Repo = "private/other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := scanReceiptFixture(2)
			tc.change(&s)
			raw, err := json.Marshal(s)
			if err != nil || CheckState("demo", bytes.NewReader(raw)) == nil {
				t.Fatal("accepted inconsistent selection", err)
			}
		})
	}
	// Even structurally consistent IDs cannot mix repositories or bind to
	// manual tasks. Recompute the IDs so the independent constraints matter.
	for _, tc := range []struct{ repo, source string }{
		{"demo/other", "todo"}, {"demo/checkout", "manual"}, {"demo/checkout", "unknown"},
	} {
		s := scanReceiptFixture(2)
		u, r := s.Tasks[1], s.ScanReceipts[0]
		u.Repo, u.Source = tc.repo, tc.source
		u.ID = scanTaskID(r, 1, u.Repo, u.Source, u.Key)
		r.TaskIDs[1] = u.ID
		if s.validateScanReceipts() == nil {
			t.Fatal("accepted mixed or invalid selection", tc)
		}
	}
}

func TestScanReceiptStrictFieldsAndLimits(t *testing.T) {
	s := scanReceiptFixture(1)
	raw, _ := json.Marshal(s)
	private, _ := json.Marshal(s.ScanReceipts)
	for _, bad := range []string{"null", "[]", "[null]", strings.Replace(string(private), "{", `{"body":"raw",`, 1),
		strings.Replace(string(private), "task_ids", "Task_ids", 1), strings.Replace(string(private), "{", `{"task_ids":[],`, 1)} {
		if CheckState("demo", bytes.NewReader(bytes.Replace(raw, private, []byte(bad), 1))) == nil {
			t.Fatal("accepted malformed scan_receipts")
		}
	}
	for _, schema := range []string{"9", "10"} {
		if err := CheckState("demo", strings.NewReader(`{"schema_version":`+schema+`,"mode":"demo"}`)); err != nil {
			t.Fatal("older volume without the optional field rejected", err)
		}
	}
	for _, n := range []int{100, 101} {
		state := scanReceiptFixture(n)
		if (state.validateScanReceipts() == nil) != (n == 100) {
			t.Fatal("unexpected task limit", n)
		}
	}
}

func TestScanReceiptRetention(t *testing.T) {
	s := scanReceiptFixture(1)
	oldest := s.ScanReceipts[0]
	for i := 1; i <= 128; i++ {
		r := scanReceipt{Key: digest(i), Request: digest(-i), BatchID: digest(i)[:24], TaskIDs: make([]string, 1)}
		task := *s.Tasks[0]
		task.IssueNumber = i + 1
		task.Key = (candidate{repo: task.Repo, source: task.Source, key: strconv.Itoa(task.IssueNumber)}).taskKey()
		task.ID = scanTaskID(r, 0, task.Repo, task.Source, task.Key)
		task.Branch, r.TaskIDs[0] = "forgepilot/"+task.ID, task.ID
		s.Tasks = append(s.Tasks, &task)
		prior := s.ScanReceipts
		s.ScanReceipts = keepScanReceipt(r, prior)
		r.TaskIDs[0] = "modified"
		if prior[len(prior)-1].Key != oldest.Key {
			t.Fatal("insertion changed the previous history")
		}
	}
	if len(s.ScanReceipts) != 128 || s.ScanReceipts[0].Key != digest(128) ||
		s.ScanReceipts[127].Key != digest(1) || s.validateScanReceipts() != nil {
		t.Fatal("wrong retention order or shared task ID slice")
	}
	s.ScanReceipts = append(s.ScanReceipts, oldest)
	if s.validateScanReceipts() == nil {
		t.Fatal("oversized receipt history accepted")
	}
}

func TestScanReceiptCorruptVolumeRefused(t *testing.T) {
	s := scanReceiptFixture(3)
	s.ScanReceipts[0].TaskIDs = s.ScanReceipts[0].TaskIDs[:2]
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	path := filepath.Join(cfg.Data, "demo.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if e, err := Open(cfg, nil, nil, nil); err == nil {
		e.Close()
		t.Fatal("opened a truncated receipt")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, after) {
		t.Fatal("startup rewrote the corrupt volume")
	}
}
