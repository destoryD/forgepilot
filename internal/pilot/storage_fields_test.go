package pilot

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var writeStateFields = flag.Bool("write-state-fields", false, "refresh the maintenance field manifest")

func TestStorageFieldManifest(t *testing.T) {
	path := filepath.Join("..", "..", "scripts", "state-fields.json")
	for _, row := range stateFields {
		for key := range row {
			if strings.IndexFunc(key, func(r rune) bool { return r > 127 }) >= 0 {
				t.Fatal("update maintenance field folding before adding non-ASCII fields")
			}
		}
	}
	for _, names := range []map[string]string{editable, liveEditable} {
		for key := range names {
			if _, exists := stateFields["pilot.fields"][key]; !exists {
				t.Fatal("missing saved setting", key)
			}
		}
	}
	want, err := json.MarshalIndent(stateFields, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *writeStateFields {
		if err := os.WriteFile(path, want, 0644); err != nil {
			t.Fatal(err)
		}
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, bytes.ReplaceAll(actual, []byte("\r\n"), []byte("\n"))) {
		t.Fatal("run go generate ./internal/pilot and commit scripts/state-fields.json", err)
	}
}

func TestStorageAmbiguousInputNeverRewritten(t *testing.T) {
	cfg, err := ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	path := filepath.Join(cfg.Data, "demo.json")
	for _, field := range []string{
		`"schema_version":999,"schema_version":3`,
		`"schema_version":999,"schema_vers\u0069on":3`,
		`"ſchema_version":0`,
		`"acceſs":{}`,
		`"MODE":"demo"`,
		`"mode":"demo"`,
		`"inflight_calls":[{}],"Inflight_Calls":[]`,
		`"access":{"AUDIT":[]}`,
		`"access":{"tokens":[],"toKens":[]}`,
		`"settings":{"history":[{"values":{"model_routes":[{"main":{"MODEL":"x"}}]}}]}`,
		`"settings":{"values":{"agents":{"specialists":[{"PROMPT":"hidden"}]}}}`,
		`"settings":{"values":{"workflow":{"manual_ci":false,"manual_ci":true}}}`,
		`"extension":{"id":"a","i\u0064":"b"}`,
		`"extension":"\ud800"`, `"extension":"\udfff"`,
		`"extension":"` + string([]byte{0xff}) + `"`,
		`"extension":` + strings.Repeat("[", 129) + strings.Repeat("]", 129),
	} {
		raw := []byte(`{"mode":"demo",` + field + `}`)
		if err := CheckState("demo", bytes.NewReader(raw)); err == nil {
			t.Errorf("offline accepted %q", field)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if engine, err := Open(cfg, nil, nil, nil); err == nil {
			engine.Close()
			t.Fatalf("opened ambiguous state %q", field)
		}
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, raw) {
			t.Fatal("changed source on failed load", err)
		}
		if entries, _ := filepath.Glob(path + ".v*.bak"); len(entries) > 0 {
			t.Fatal("backed up rejected state", entries)
		}
	}
}

func TestStoragePreservesMapsAndValidUnicode(t *testing.T) {
	raw := []byte(`{"mode":"demo","schema_version":4,"extension":{"x":1,"X":2,"acceß":true},"last_scan":"\ud83d\ude03 \\ud800","repo_spend":{"owner/A":1,"owner/a":2}}`)
	var db State
	if !decodeStoredState(raw, &db) || db.Scan != "😃 \\ud800" || db.RepoSpend["owner/A"] != 1 || db.RepoSpend["owner/a"] != 2 {
		t.Fatal("unexpected normalization")
	}
	// Publication uses Go names. The contents of its Original map are
	// arbitrary repository paths even when they resemble real struct keys.
	for _, input := range []struct {
		body string
		want bool
	}{
		{`{"pending":{"abc":{"Original":{"Title":"t","title":"u"}}}}`, true},
		{`{"pending":{"abc":{"original":{}}}}`, false},
		{`{"pending":{"abc":{"Original":{"a":1,"a":2}}}}`, false},
		{`{"history":{"ABC":[{"Status":"running"}]}}`, false},
		{`{"goal_plans":[{"call":{"Stage":"plan"}}]}`, false},
		{`{"inflight_calls":[{"sLot":"main"}]}`, false},
		{`{"tasks":[{"logs":[{"TIME":1}]}]}`, false},
	} {
		if stateObject.Object([]byte(input.body), 128) != input.want {
			t.Error(input.body)
		}
	}
}

func TestOverlayRejectsNoncanonicalNestedFields(t *testing.T) {
	base, err := ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"Main":{"prompt":"case alias"}}`,
		`{"main":{"prompt":"value","Prompt":"alias"}}`,
		`{"main":{"prompt":"first","prompt":"second"}}`,
	} {
		if _, err := overlay(base, fields{"agents": json.RawMessage(body)}); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestConfigAmbiguousInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, input := range []string{
		`null`, `{"mode":"live","mode":"demo"}`, `{"MODE":"demo"}`,
		`{"daily_usd":0,"daily_\u0075sd":1}`,
		`{"repositories":[{"paths":[],"Paths":[] }]}`,
		`{"agents":{"main":{"max_tokens":1,"max_toKens":2000}}}`,
		`{"workflow":{"manual_ci":false,"manual_ci":true}}`,
		`{"issue_label":"\udc00"}`,
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil {
			t.Error("accepted", input)
		}
	}
}

func BenchmarkStorageDecoding(b *testing.B) {
	t := &Task{ID: "abcd", Repo: "test/repo", Title: "Sample", Status: "running", Description: strings.Repeat("details ", 900), Logs: make([]Event, 10)}
	db := State{Mode: "demo", Schema: stateSchema}
	for range 1000 {
		db.Tasks = append(db.Tasks, t)
	}
	raw, err := json.Marshal(db)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var dst State
		if !decodeStoredState(raw, &dst) {
			b.Fatal("decode failed")
		}
	}
}
