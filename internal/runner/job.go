package runner

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"unicode"
)

var invalid = errors.New("invalid test job")

// Count entries as they arrive. A body size limit alone still permits
// millions of small map entries, or a giant list of empty command arguments.
func parseJob(r io.Reader) (job, error) {
	d := json.NewDecoder(r)
	var j job
	if err := delim(d, '{'); err != nil {
		return j, err
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return j, err
		}
		switch key {
		case "image":
			if j.Image != "" {
				return j, invalid
			}
			if err = d.Decode(&j.Image); err != nil {
				return j, err
			}
			if j.Image == "" || len(j.Image) > 512 || strings.HasPrefix(j.Image, "-") {
				return j, invalid
			}
		case "command":
			if j.Command != nil {
				return j, invalid
			}
			if err = delim(d, '['); err != nil {
				return j, err
			}
			for d.More() {
				var arg *string
				if err = d.Decode(&arg); err != nil {
					return j, err
				}
				if arg == nil || len(j.Command) >= 128 || len(*arg) > 4096 {
					return j, invalid
				}
				j.Command = append(j.Command, *arg)
			}
			if len(j.Command) == 0 || j.Command[0] == "" {
				return j, invalid
			}
			if err = delim(d, ']'); err != nil {
				return j, err
			}
		case "files":
			if j.Files != nil {
				return j, invalid
			}
			if err = delim(d, '{'); err != nil {
				return j, err
			}
			j.Files = make(map[string]string)
			total := 0
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return j, err
				}
				name, ok := key.(string)
				if !ok || !fs.ValidPath(name) || name == "." || len(name) > 512 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
					return j, invalid
				}
				if _, dup := j.Files[name]; dup || len(j.Files) >= 16000 {
					return j, invalid
				}
				var src *string
				if err = d.Decode(&src); err != nil {
					return j, err
				}
				if src == nil || len(*src) > 1<<20 || strings.IndexByte(*src, 0) >= 0 {
					return j, invalid
				}
				total += len(*src)
				if total > 24<<20 {
					return j, invalid
				}
				j.Files[name] = *src
			}
			if err = delim(d, '}'); err != nil {
				return j, err
			}
		default:
			return j, invalid
		}
	}
	if err := delim(d, '}'); err != nil {
		return j, err
	}
	if _, err := d.Token(); err != io.EOF || j.Image == "" || len(j.Command) == 0 || len(j.Files) == 0 {
		return j, invalid
	}
	return j, nil
}

func delim(d *json.Decoder, want json.Delim) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok != want {
		return invalid
	}
	return nil
}
