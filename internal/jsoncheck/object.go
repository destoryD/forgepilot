// Package jsoncheck validates JSON before decoding it into a Go struct.
// It rejects ambiguities which the standard decoder silently normalizes.
package jsoncheck

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Records maps struct names to field names and child types. [] denotes
// array elements, * denotes map values, and "" is a scalar or unknown field.
// Dynamic dictionary keys are case-sensitive and never treated as fields.
type Records map[string]map[string]string

type Schema struct {
	root   string
	fields Records
	names  Records
}

func New(root string, fields Records) *Schema {
	s := &Schema{root: root, fields: fields, names: Records{}}
	for record, spec := range fields {
		s.names[record] = make(map[string]string, len(spec))
		for name := range spec {
			s.names[record][fold(name)] = name
		}
	}
	return s
}

// Like encoding/json, match simple Unicode folding, including the Kelvin sign.
func fold(key string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf {
			if r >= 'a' && r <= 'z' {
				return r - ('a' - 'A')
			}
			return r
		}
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, key)
}

// An unmatched UTF-16 surrogate and a literal replacement character decode
// to the same string. Inspect escapes before the decoder normalizes them.
// The decoder checks JSON syntax and all remaining escape sequences.
func validText(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i+1:]
		if len(raw) == 0 {
			return false
		}
		if raw[0] != 'u' {
			raw = raw[1:]
			continue
		}
		if len(raw) < 5 {
			return false
		}
		code, err := strconv.ParseUint(string(raw[1:5]), 16, 16)
		if err != nil {
			return false
		}
		raw = raw[5:]
		if code < 0xd800 || code > 0xdfff {
			continue
		}
		if code > 0xdbff || len(raw) < 6 || raw[0] != '\\' || raw[1] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[2:6]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		raw = raw[6:]
	}
}

// Request applies the API's stricter rule for untyped JSON objects, rejecting
// all case-insensitive duplicate keys at any level, including unknown fields.
func Request(raw []byte) bool { return (*Schema)(nil).Object(raw, 32) }

func (s *Schema) Object(raw []byte, limit int) bool {
	if !validText(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var root string
	if s != nil {
		root = s.root
	}
	if !s.value(d, root, 0, limit) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func (s *Schema) value(d *json.Decoder, kind string, depth, limit int) bool {
	if depth > limit {
		return false
	}
	token, err := d.Token()
	if err != nil || depth == 0 && token != json.Delim('{') {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		var fields, names map[string]string
		var element string
		if s != nil {
			if strings.HasPrefix(kind, "*") {
				element = kind[1:]
			} else {
				fields, names = s.fields[kind], s.names[kind]
			}
		}
		for d.More() {
			t, err := d.Token()
			key, ok := t.(string)
			if err != nil || !ok {
				return false
			}
			child := element
			if s == nil {
				key = fold(key)
			} else if fields != nil {
				child, ok = fields[key]
				if !ok && names[fold(key)] != "" {
					return false
				}
			}
			if seen[key] || !s.value(d, child, depth+1, limit) {
				return false
			}
			seen[key] = true
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		child, _ := strings.CutPrefix(kind, "[]")
		for d.More() {
			if !s.value(d, child, depth+1, limit) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	}
	return true
}
