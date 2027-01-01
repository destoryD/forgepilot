package jsoncheck

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequest(t *testing.T) {
	for _, valid := range []string{
		`{}`, `{"emoji":"\ud83d\ude00","opaque":"\\ud800"}`,
		`{"valid":"\\\uD800\uDC00","a":[true,false,null,{},1.25,1e+6]}`,
		`{"one":{"k":1},"two":{"K":1}}`,
	} {
		if !Request([]byte(valid)) {
			t.Errorf("rejected %q", valid)
		}
	}
	for _, invalid := range []string{
		`null`, `{}{}`, `{"a":{"x":1,"X":2}}`, `{"k":1,"\u212a":1}`,
		`{"value":"\udc00"}`, `{"a":"\ud800\u1234"}`, `{"a":"\ud800\ud801"}`,
		`{"a":"\ud800\\uDC00"}`, `{"a":"\u0?"}`, `{"z":"\`, `{"z":"\uf`,
		`{"bad":"\ud800"}`, `{"test":1,"teſt":2}`, `{"σ":1,"ς":2}`,
		`{"d":` + strings.Repeat("[", 33) + strings.Repeat("]", 33) + `}`,
	} {
		if Request([]byte(invalid)) {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestObjectWithNulls(t *testing.T) {
	s := New("state", Records{
		"state":    {"settings": "settings", "history": "*[]row"},
		"settings": {"version": ""},
		"row":      {"replay": ""},
	})
	raw := []byte(`{"settings":{"version":null},"history":{"abc":[{},{"replay":null}],"def":[{"replay":false}]}}`)
	var seen []int
	if !s.ObjectWithNulls(raw, 128, func(record, field string, index int) {
		if !(record == "settings" && field == "version" || record == "row" && field == "replay") {
			t.Errorf("unexpected null field %s.%s", record, field)
		}
		seen = append(seen, index)
	}) || len(seen) != 2 || seen[0] != -1 || seen[1] != 1 {
		t.Errorf("null field indices %v", seen)
	}
}

func TestSchemaChecksKnownFieldTokens(t *testing.T) {
	base := New("record", Records{"record": {"limit": "", "children": "[]record"}})
	checked := base.WithFieldCheck(func(record, field string, token json.Token) bool {
		if record != "record" || field != "limit" {
			return true
		}
		return token == json.Number("1e-999")
	})
	good := []byte(`{"children":[{"limit":1e-999}],"extra":{"limit":null}}`)
	bad := []byte(`{"children":[{"limit":null}]}`)
	if !checked.Object(good, 32) || checked.Object(bad, 32) || !base.Object(bad, 32) {
		t.Fatal("unexpected validation scope or numeric conversion")
	}
}

func FuzzRequest(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":"\ud800"}`, `{"n":1,"N":2}`, `{"a":[[1]]}`, `{"a":1e+100}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if Request([]byte(raw)) && !json.Valid([]byte(raw)) {
			t.Fatalf("invalid request accepted %q", raw)
		}
	})
}
