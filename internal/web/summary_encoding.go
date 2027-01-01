package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"forgepilot/internal/pilot"
)

const minSummaryGzip = 16 << 10

var encodingWeight = regexp.MustCompile(`(?i)^q=(0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)$`)

// Enable compression only for an explicit gzip offer. Honor a preferred
// identity encoding, and decline ambiguous or malformed target weights.
func acceptsSummaryGzip(header http.Header) bool {
	weights := map[string]float64{}
	for _, field := range header.Values("Accept-Encoding") {
		for token := range strings.SplitSeq(field, ",") {
			name, param, weighted := strings.Cut(token, ";")
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "gzip" && name != "identity" {
				continue
			}
			if _, repeated := weights[name]; repeated {
				return false
			}
			q := 1.0
			if weighted {
				match := encodingWeight.FindStringSubmatch(strings.TrimSpace(param))
				if match == nil {
					return false
				}
				q, _ = strconv.ParseFloat(match[1], 64)
			}
			weights[name] = q
		}
	}
	return weights["gzip"] > 0 && weights["gzip"] >= weights["identity"]
}

var summaryWriters = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return z
}}

func compressSummary(body []byte) []byte {
	if len(body) < minSummaryGzip {
		return nil
	}
	var out bytes.Buffer
	z := summaryWriters.Get().(*gzip.Writer)
	z.Reset(&out)
	// A bytes.Buffer cannot return a write error.
	_, _ = z.Write(body)
	_ = z.Close()
	z.Reset(io.Discard)
	summaryWriters.Put(z)
	return out.Bytes()
}

// Use separate validators for requests with and without gzip negotiation,
// including small bodies. A matching offer can take the engine's 304 path
// without serializing a potentially large report just to learn its size.
// Preserve the summary's existing tag format. For reports, prefix the
// entire validator so the admin-only planning scope stays intact.
func writeEncodedView(w http.ResponseWriter, r *http.Request, summary bool, read func(string) (pilot.TaskView, error)) {
	w.Header().Add("Vary", "Accept-Encoding")
	enabled := acceptsSummaryGzip(r.Header)
	prior := r.Header.Get("If-None-Match")
	plain, auto := `"`, `"auto.`
	if summary {
		plain, auto = `"summary.`, `"summary.auto.`
	}
	if enabled {
		if suffix, ok := strings.CutPrefix(prior, auto); ok {
			prior = plain + suffix
		} else {
			prior = ""
		}
	}
	v, err := read(prior)
	if err == nil && enabled {
		v.ETag = auto + strings.TrimPrefix(v.ETag, plain)
		if encoded := compressSummary(v.Body); encoded != nil {
			v.Body = encoded
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	writeTaskView(w, v, err)
}
