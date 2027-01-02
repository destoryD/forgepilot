package pilot

import (
	"encoding/json"
	"math"
	"slices"
	"time"
)

type tokenArchivedUsage struct {
	Input  int64   `json:"input"`
	Output int64   `json:"output"`
	Cost   float64 `json:"cost_usd"`
}

type tokenHistoryRow struct {
	tokenBucket
	Archived      int64               `json:"archived"`
	ArchivedUsage *tokenArchivedUsage `json:"archived_usage,omitempty"`
}
type tokenHistory struct {
	View     string            `json:"view"`
	Mode     string            `json:"mode"`
	Day      string            `json:"day"`
	From     string            `json:"from"`
	Planning bool              `json:"planning"`
	Partial  bool              `json:"partial"`
	Rows     []tokenHistoryRow `json:"rows"`
}
type taskUsageTail struct {
	repo   string
	calls  []CallRecord
	cost   float64
	recent bool
}

// Read the same scoped, settled sources as the detailed report. Snapshot
// immutable call tails under the scheduler lock, then group outside it.
func (e *Engine) TokenHistoryView(actor AccessEntry, prior string) (TaskView, error) {
	return e.tokenView(actor, prior, "token_history")
}

func (e *Engine) tokenView(actor AccessEntry, prior, projection string) (TaskView, error) {
	e.mu.Lock()
	actor, ok := e.currentActorLocked(actor)
	if !ok {
		e.mu.Unlock()
		return TaskView{}, ErrAccountCredentials
	}
	e.day()
	tag := actor.ViewTag(e.revisionPulse.tag)
	salt, prefix := "token-history-v4", `"tokens.`
	switch projection {
	case "token_today":
		salt, prefix = "token-today-v1", `"token_today.`
	case "token_month":
		salt, prefix = "token-month-v2", `"token_month.`
	}
	etag := digest([]any{salt, tag, actor.ID, actor.sessionID, actor.Role, actor.Scope, actor.Repositories, e.db.Day})
	view := TaskView{StateTag: tag, ETag: prefix + etag + `"`}
	if view.ETag == prior {
		e.mu.Unlock()
		return view, nil
	}
	h := tokenHistory{View: projection, Mode: e.db.Mode, Planning: e.showPlanning(actor), Day: e.db.Day, Rows: []tokenHistoryRow{}}
	switch projection {
	case "token_today":
		h.From = h.Day
	case "token_month":
		h.From = h.Day[:8] + "01"
	default:
		h.From = tokenStart(h.Day)
	}
	var tasks []taskUsageTail
	var plans []PlanRecord
	if h.Mode == "live" {
		h.Partial = e.fault != nil
		if a := e.db.TokenArchive; a != nil {
			// The archive is sorted by day first. Exclude earlier days
			// before copying the requested dashboard period under the lock.
			start := 0
			if projection != "token_history" {
				start, _ = slices.BinarySearchFunc(a.Rows, tokenBucket{Day: h.From}, compareTokenBucket)
			}
			for _, r := range a.Rows[start:] {
				if actor.AllowsRepo(r.Repo) && (r.Kind == "task" || h.Planning) && r.Day >= h.From && r.Day <= h.Day {
					h.Rows = append(h.Rows, tokenHistoryRow{tokenBucket: r, Archived: r.Calls})
				}
			}
		}
		// A planning-only gap or a full tail in a different repository
		// cannot truncate an account's short, unarchived task histories.
		couldHaveLost := h.Planning || len(h.Rows) != 0
		first, _ := time.Parse(time.DateOnly, h.From)
		for _, t := range e.db.Tasks {
			if len(t.Calls) == 0 && t.Cost == 0 || !actor.AllowsRepo(t.Repo) {
				continue
			}
			if tasks == nil && !actor.Restricted() {
				tasks = make([]taskUsageTail, 0, len(e.db.Tasks))
			}
			couldHaveLost = couldHaveLost || len(t.Calls) >= taskCallLimit
			recent := !t.Created.Before(first) || !t.Updated.Before(first) || t.Created.IsZero() && t.Updated.IsZero()
			tasks = append(tasks, taskUsageTail{repo: t.Repo, calls: t.Calls, cost: t.Cost, recent: recent})
		}
		if a := e.db.TokenArchive; a != nil && couldHaveLost && a.IncompleteThrough >= h.From {
			h.Partial = true
		}
		if h.Planning {
			for _, p := range e.db.Plans {
				if p.Call.Status != "running" {
					plans = append(plans, p.PlanRecord)
				}
			}
		}
	}
	e.mu.Unlock()
	representable := h.merge(tasks, plans)
	var err error
	if projection != "token_history" {
		if !representable {
			return TaskView{}, errTokenToday
		}
		view.Body, err = h.periodJSON()
	} else {
		view.Body, err = json.Marshal(h)
	}
	if err != nil {
		return TaskView{}, err
	}
	return view, nil
}

// A legacy task can have a lifetime charge but no matching receipts. A
// missing lifetime total, in contrast, is not evidence of missing calls.
// Match report-data.js for summation noise and six-decimal USD boundaries.
func tokenHistoryCostGap(booked, retained float64) bool {
	if booked <= retained {
		return false
	}
	if retained == 0 || booked-retained > 1e-10*max(1, booked) {
		return true
	}
	if retained < 1e-6 {
		return booked >= 1e-6
	}
	micros := func(amount float64) float64 {
		n := amount * 1e6
		tolerance := min(64*0x1p-52*n, 1e-6)
		return math.Round(n + tolerance)
	}
	return micros(booked) != micros(retained)
}

// A detailed history marks an unrepresentable bucket as partial. The
// single dashboard number must not silently omit such a charge.
func (h *tokenHistory) merge(tasks []taskUsageTail, plans []PlanRecord) bool {
	representable := true
	compact := h.View == "token_today" || h.View == "token_month"
	type key struct{ day, repo, kind string }
	rows := make(map[key]int, len(h.Rows))
	for i, r := range h.Rows {
		// Start the read-side sum at the published archive amount,
		// just as we would after reopening the same snapshot.
		h.Rows[i].charges = costSum{}
		// These are copies of the stored buckets. Keep their exact values
		// before adding retained calls, including charges too small to
		// recover by subtracting the retained cost from the merged total.
		if r.Archived > 0 && !compact {
			h.Rows[i].ArchivedUsage = &tokenArchivedUsage{Input: r.Input, Output: r.Output, Cost: r.Cost}
		}
		rows[key{r.Day, r.Repo, r.Kind}] = i
	}
	// Consecutive calls usually belong to the same task and UTC day.
	// Recheck both boundaries since tasks need not be in time order.
	var start, end time.Time
	var date string
	var last key
	lastIndex := -1
	add := func(repo, kind string, c CallRecord, estimated bool) {
		if c.Status == "simulated" {
			return
		}
		if c.Time.Before(start) || !c.Time.Before(end) {
			start = c.Time.UTC().Truncate(24 * time.Hour)
			end = start.Add(24 * time.Hour)
			date = start.Format(time.DateOnly)
		}
		if c.Time.IsZero() || date > h.Day {
			h.Partial = true
			return
		}
		if date < h.From {
			return
		}
		k := key{date, repo, kind}
		i, exists := lastIndex, lastIndex >= 0 && k == last
		if !exists {
			i, exists = rows[k]
		}
		if exists {
			last, lastIndex = k, i
			if !h.Rows[i].add(c, estimated) {
				h.Partial = true
				representable = false
			}
			return
		}
		r := tokenHistoryRow{tokenBucket: tokenBucket{Day: date, Repo: repo, Kind: kind}}
		if !r.add(c, estimated) {
			h.Partial = true
			representable = false
			return
		}
		last, lastIndex = k, len(h.Rows)
		rows[k] = lastIndex
		h.Rows = append(h.Rows, r)
	}
	for _, t := range tasks {
		// Compare the lifetime total against all retained dates, including
		// expired calls. A full tail may already have rolled into the archive.
		var retained costSum
		for _, c := range t.calls {
			add(t.repo, "task", c, false)
			if c.Status != "simulated" {
				retained.add(c.Cost)
				t.recent = t.recent || date >= h.From
			}
		}
		if t.recent && len(t.calls) < taskCallLimit && tokenHistoryCostGap(t.cost, retained.value()) {
			h.Partial = true
		}
	}
	for _, p := range plans {
		add(p.Repo, "planning", p.Call, p.Estimated)
	}
	if !compact {
		slices.SortFunc(h.Rows, func(a, b tokenHistoryRow) int { return compareTokenBucket(a.tokenBucket, b.tokenBucket) })
	}
	return representable
}
