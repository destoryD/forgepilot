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
