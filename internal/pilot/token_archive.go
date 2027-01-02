package pilot

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"forgepilot/internal/forge"
)

const (
	tokenHistoryDays       = 366
	tokenBucketLimit       = 16384
	taskCallLimit          = 100
	maxTokenCounter  int64 = 1<<53 - 1
)

// Only retired calls are aggregated. The live tail stays authoritative and
// can still serve the detailed report, retry logic and individual task views.
type tokenArchive struct {
	Rows              []tokenBucket `json:"rows"`
	IncompleteThrough string        `json:"incomplete_through,omitempty"`
}

type tokenBucket struct {
	Day       string        `json:"day"`
	Repo      string        `json:"repo"`
	Kind      string        `json:"kind"`
	Calls     int64         `json:"calls"`
	Missing   int64         `json:"missing"`
	Estimated int64         `json:"estimated"`
	Failed    int64         `json:"failed"`
	Input     int64         `json:"input"`
	Output    int64         `json:"output"`
	Read      int64         `json:"read"`
	Write     int64         `json:"write"`
	Cost      float64       `json:"cost_usd"`
	Coverage  tokenCoverage `json:"cache_coverage,omitzero"`
	// Keep the compensation by value for rollback. Only Cost is durable.
	charges costSum
}

var errTokenArchive = errors.New("invalid token usage archive")

// Count only metered receipts whose cache fields could be inspected. Rows
// archived by older versions retain their token totals but contribute no
// observations. Keep this a value: read-side merges and rollback snapshots
// copy buckets and must never share mutable counts with the live ledger.
type tokenCoverage struct {
	Known    int64 `json:"known"`
	Reported int64 `json:"reported"`
}

func (c *tokenCoverage) UnmarshalJSON(raw []byte) error {
	type plain tokenCoverage
	v := plain{Reported: -1}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || v.Known < 1 || v.Reported < 0 || v.Reported > v.Known {
		return errTokenArchive
	}
	*c = tokenCoverage(v)
	return nil
}

func (a *tokenArchive) UnmarshalJSON(raw []byte) error {
	type plain tokenArchive
	var value plain
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&value) != nil || value.Rows == nil || len(value.Rows) > tokenBucketLimit {
		return errTokenArchive
	}
	*a = tokenArchive(value)
	return nil
}

// The standard decoder maps absent or null counters to zero. Every counter
// in a persisted aggregate must be explicit, including a genuine zero cost.
func (r *tokenBucket) UnmarshalJSON(raw []byte) error {
	type plain tokenBucket
	b := plain{Missing: -1, Estimated: -1, Failed: -1, Input: -1, Output: -1, Read: -1, Write: -1, Cost: -1}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil || !tokenBucket(b).validTotals() {
		return errTokenArchive
	}
	*r = tokenBucket(b)
	return nil
}

func (r tokenBucket) validTotals() bool {
	c := r.Coverage
	return r.Calls > 0 && r.Calls <= maxTokenCounter && r.Estimated >= 0 && r.Estimated <= r.Calls &&
		r.Failed >= 0 && r.Failed <= r.Calls && r.Missing >= 0 && r.Missing <= r.Calls &&
		r.Input >= 0 && r.Output >= 0 && r.Output <= maxTokenCounter && r.Input <= maxTokenCounter-r.Output &&
		(r.Calls == r.Missing) == (r.Input+r.Output == 0) && r.Input+r.Output >= r.Calls-r.Missing &&
		r.Read >= 0 && r.Read <= r.Input && r.Write >= 0 && r.Write <= r.Input-r.Read && validCost(r.Cost) &&
		c.Known <= r.Calls-r.Missing && c.Reported >= 0 && c.Reported <= min(c.Known, r.Input) &&
		(c.Known < r.Calls-r.Missing || c.Reported > 0 || r.Read+r.Write == 0)
}

func validTokenDay(day string) bool {
	at, err := time.Parse(time.DateOnly, day)
	return err == nil && at.Year() > 0
}

func tokenStart(day string) string {
	at, _ := time.Parse(time.DateOnly, day)
	return at.AddDate(0, 0, 1-tokenHistoryDays).Format(time.DateOnly)
}

func compareTokenBucket(a, b tokenBucket) int {
	return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Kind, b.Kind))
}

func (s *State) validateTokenArchive() error {
	a := s.TokenArchive
	if a == nil {
		return nil
	}
	if s.Mode != "live" || s.Schema != 10 || !validTokenDay(s.Day) ||
		a.Rows == nil || len(a.Rows) > tokenBucketLimit ||
		len(a.Rows) == 0 && a.IncompleteThrough == "" && s.lastFullTailDay() == "" ||
		a.IncompleteThrough != "" && (!validTokenDay(a.IncompleteThrough) || a.IncompleteThrough > s.Day) {
		return errTokenArchive
	}
	// Canonicalize the order at open, then use binary search for updates.
	slices.SortFunc(a.Rows, compareTokenBucket)
	for i, r := range a.Rows {
		if !validTokenDay(r.Day) || r.Day > s.Day || !forge.ValidTarget(r.Repo, "main") ||
			r.Kind != "task" && r.Kind != "planning" || !r.validTotals() ||
			i > 0 && compareTokenBucket(a.Rows[i-1], r) == 0 {
			return errTokenArchive
		}
	}
	return nil
}

// Older schema-10 readers may accept and then erase the new field.
func CheckTokenArchive(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode || e.db.TokenArchive == nil {
		return errTokenArchive
	}
	return e.validateState()
}

func (s *State) trimTokenArchive() {
	a := s.TokenArchive
	if a == nil {
		return
	}
	from := tokenStart(s.Day)
	i := 0
	for i < len(a.Rows) && a.Rows[i].Day < from {
		i++
	}
	if i > 0 {
		a.Rows = slices.Delete(a.Rows, 0, i)
	}
	if a.IncompleteThrough < from {
		a.IncompleteThrough = ""
	}
	if len(a.Rows) == 0 && a.IncompleteThrough == "" && s.lastFullTailDay() < from {
		s.TokenArchive = nil
	}
}

// The latest known date is a conservative upper bound for a legacy gap.
// Never renew a warning just because a full, idle tail survives a restart.
func (s *State) lastFullTailDay() string {
	var latest time.Time
	unknown := false
	visit := func(at time.Time) {
		if at.IsZero() {
			unknown = true
		} else if at.After(latest) {
			latest = at
		}
	}
	if len(s.Plans) >= planHistoryLimit {
		for _, p := range s.Plans {
			visit(p.Call.Time)
		}
	}
	for _, t := range s.Tasks {
		if t != nil && len(t.Calls) >= taskCallLimit {
			for _, c := range t.Calls {
				visit(c.Time)
			}
		}
	}
	if unknown {
		return s.Day
	}
	if latest.IsZero() {
		return ""
	}
	return min(s.Day, latest.UTC().Format(time.DateOnly))
}

// Persist an empty archive at the first full tail. A restart before the
// next call can then distinguish exact capacity from a legacy truncation.
func (s *State) markFullTail() {
	if s.Mode == "live" && s.TokenArchive == nil {
		s.TokenArchive = &tokenArchive{Rows: []tokenBucket{}}
	}
}

// A full legacy history may have lost receipts before this binary first
// saw it. Never synthesize usage from budgets or a task's lifetime charge.
func (s *State) openTokenArchive() {
	if s.Mode != "live" {
		return
	}
	if s.TokenArchive != nil {
		s.trimTokenArchive()
		return
	}
	if day := s.lastFullTailDay(); day >= tokenStart(s.Day) {
		s.TokenArchive = &tokenArchive{Rows: []tokenBucket{}, IncompleteThrough: day}
	}
}

func (b *tokenBucket) add(c CallRecord, estimated bool) bool {
	if c.Status != "ok" && c.Status != "failed" && c.Status != "interrupted" ||
		c.Usage.Input < 0 || c.Usage.Output < 0 || !validCost(c.Cost) {
		return false
	}
	u := c.Usage.Normalized()
	if int64(u.Input) > maxTokenCounter || int64(u.Output) > maxTokenCounter {
		return false
	}
	n := *b
	n.Calls++
	if c.Status != "ok" {
		n.Failed++
	}
	if c.Estimated || estimated {
		n.Estimated++
	}
	if u.Input == 0 && u.Output == 0 {
		n.Missing++
	} else {
		n.Coverage.Known++
		if u.CacheReported() {
			n.Coverage.Reported++
		}
	}
	n.Input += int64(u.Input)
	n.Output += int64(u.Output)
	n.Read += int64(u.CacheRead)
	n.Write += int64(u.CacheWrite)
	n.Cost = n.charges.book(n.Cost, c.Cost)
	if !n.validTotals() {
		return false
	}
	*b = n
	return true
}

// Called under the same lock as removal from the detailed history. No
// auxiliary writes, external requests, or changes to daily budget balances.
func (s *State) archiveCall(repo, kind string, c CallRecord, estimated bool) {
	if s.Mode != "live" || c.Status == "simulated" {
		return
	}
	at := c.Time.UTC().Format(time.DateOnly)
	if !c.Time.IsZero() && at < tokenStart(s.Day) {
		return
	}
	if s.TokenArchive == nil {
		s.TokenArchive = &tokenArchive{Rows: []tokenBucket{}}
	}
	a := s.TokenArchive
	if c.Time.IsZero() || at > s.Day || !validTokenDay(at) || !forge.ValidTarget(repo, "main") {
		a.IncompleteThrough = s.Day
		return
	}
	row := tokenBucket{Repo: repo, Kind: kind, Day: at}
	i, exists := slices.BinarySearchFunc(a.Rows, row, compareTokenBucket)
	if exists {
		row = a.Rows[i]
	}
	if !row.add(c, estimated) {
		a.IncompleteThrough = max(a.IncompleteThrough, at)
		return
	}
	if exists {
		a.Rows[i] = row
		return
	}
	if len(a.Rows) == tokenBucketLimit {
		// Keep the most recent keys even when a long-lived task retires
		// an older call after today's high volume has filled the archive.
		if i == 0 {
			a.IncompleteThrough = max(a.IncompleteThrough, at)
			return
		}
		a.IncompleteThrough = max(a.IncompleteThrough, a.Rows[0].Day)
		a.Rows = slices.Delete(a.Rows, 0, 1)
		i--
	}
	a.Rows = slices.Insert(a.Rows, i, row)
}

// A planning authorization can fail to persist. Do not mutate its previous
// archive while preparing the snapshot that displaces the oldest receipt.
func (a *tokenArchive) clone() *tokenArchive {
	if a == nil {
		return nil
	}
	return &tokenArchive{Rows: slices.Clone(a.Rows), IncompleteThrough: a.IncompleteThrough}
}
