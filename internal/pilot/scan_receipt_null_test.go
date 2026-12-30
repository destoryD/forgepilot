package pilot

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestScanReceiptExplicitNullIssueNumber(t *testing.T) {
	s := scanReceiptFixture(2)
	// Place an unrelated historical row before both receipt members.
	old := *s.Tasks[1]
	old.ID, old.Key = digest("historic")[:16], digest("historic-key")
	old.Branch = "forgepilot/" + old.ID
	s.Tasks = append([]*Task{&old}, s.Tasks...)
	encode := func(i int, field string) []byte {
		t.Helper()
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		row, err := json.Marshal(s.Tasks[i])
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Replace(raw, row, []byte("{"+field+","+string(row[1:])), 1)
	}
	for _, raw := range [][]byte{
		encode(0, `"issue_number":null`),
		encode(2, `"issue_number":0`),
		encode(2, `"extension":{"issue_number":null}`),
	} {
		if err := CheckState("demo", bytes.NewReader(raw)); err != nil {
			t.Fatal("rejected an unrelated or valid issue number", err)
		}
	}

	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	path := filepath.Join(cfg.Data, "demo.json")
	for _, key := range []string{`"issue_number":null`, `"issue_num\u0062er" : null  `} {
		raw := encode(2, key)
		if err := CheckState("demo", bytes.NewReader(raw)); err == nil {
			t.Fatal("offline check accepted a null issue number on a bound non-Issue task")
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if e, err := Open(cfg, nil, nil, nil); err == nil {
			e.Close()
			t.Fatal("opened a receipt with a null issue number")
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, raw) {
			t.Fatal("failed startup rewrote the volume")
		}
	}
	s.ScanReceipts = nil
	if err := CheckState("demo", bytes.NewReader(encode(2, `"issue_number":null`))); err != nil {
		t.Fatal("legacy volume without receipts must remain readable", err)
	}
}
