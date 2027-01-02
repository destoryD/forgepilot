package pilot

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

// Repository caps are additional restrictions on the shared scheduler.
// Keeping zero fields omitted preserves deployment hashes on upgrade.
func (c Config) validateRepoLimits() error {
	estimates := c.routeEstimates()
	for _, r := range c.Repos {
		if r.Workers < 0 || r.Workers > 64 {
			return fmt.Errorf("仓库 %s 的并发数应为 0–64，0 表示继承全局设置", r.Name)
		}
		if !validCost(r.DailyUSD) || r.DailyUSD > 1e9 {
			return fmt.Errorf("仓库 %s 的每日预算应为 0 至 10 亿美元，0 表示继承全局设置", r.Name)
		}
		if estimate := estimates.forRepo(r.Name); r.DailyUSD > 0 && exceedsCostCeiling(estimate, r.DailyUSD) {
			// Hide a binary tail in the suggested budget only if the shorter
			// decimal would itself cover this reservation.
			if hint := math.Floor(estimate*1e8) / 1e8; hint > 0 && !exceedsCostCeiling(estimate, hint) {
				estimate = hint
			}
			return fmt.Errorf("仓库 %s 的每日预算不足以预留一次执行费用（至少 $%g）", r.Name, estimate)
		}
	}
	return nil
}

type repoLoad struct {
	Approval bool    `json:"require_approval"`
	Running  int     `json:"running"`
	Reserved float64 `json:"reserved_usd"`
	Workers  int     `json:"workers"`
	Budget   float64 `json:"daily_usd"`
	Spent    float64 `json:"spent_usd"`
}

func (e *Engine) currentRepoLoad() map[string]repoLoad {
	return e.repoLoadWithFiles(nil)
}

// Read active tasks once under the engine mutex. Only queue scans need the
// file index, and it must not survive the scan or a change to active files.
func (e *Engine) repoLoadWithFiles(busy busyFiles) map[string]repoLoad {
	out := make(map[string]repoLoad, len(e.cfg.Repos))
	for _, r := range e.cfg.Repos {
		item := repoLoad{Workers: e.cfg.Workers, Budget: e.cfg.Budget, Spent: e.db.RepoSpend[strings.ToLower(r.Name)]}
		item.Approval = e.cfg.Approval
		if r.Workers > 0 {
			item.Workers = min(item.Workers, r.Workers)
		}
		if r.DailyUSD > 0 {
			item.Budget = min(item.Budget, r.DailyUSD)
		}
		out[r.Name] = item
	}
	for _, p := range e.cfg.RepoPolicies {
		if v, ok := out[p.Repo]; ok && p.Approval {
			v.Approval = true
			out[p.Repo] = v
		}
	}
	// Keep the same compensated sum as the global reservation ledger.
	costs := map[string][]float64{}
	if e.planCancel != nil {
		p := e.db.Plans[0]
		usage := out[p.Repo]
		usage.Running++
		costs[p.Repo] = []float64{p.Estimate}
		out[p.Repo] = usage
	}
	remaining := len(e.active)
	for _, t := range e.db.Tasks {
		if remaining == 0 {
			break
		}
		if _, ok := e.active[t.ID]; !ok {
			continue
		}
		if busy != nil && len(t.Files) != 0 {
			busy.add(t)
		}
		if load, ok := out[t.Repo]; ok {
			load.Running++
			costs[t.Repo] = append(costs[t.Repo], t.reservation)
			out[t.Repo] = load
		}
		remaining--
	}
	for repo, amounts := range costs {
		load := out[repo]
		load.Reserved = sumCosts(amounts)
		out[repo] = load
	}
	return out
}

// claim refreshes repoLoad immediately before iterating over candidates.
// A journal replay needs a worker but incurs no additional model cost.
func (e *Engine) canDispatchRepo(t *Task, amount float64) bool {
	load, ok := e.repoLoad[t.Repo]
	// A removed repository is handled by execute instead of stranding work.
	return !ok || load.Running < load.Workers && load.canReserve(amount)
}

func (load repoLoad) canReserve(amount float64) bool {
	return amount == 0 || canReserveDaily(load.Spent+load.Reserved, amount, load.Budget)
}

func validCost(v float64) bool { return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }

// Validate even when evaluating a backup offline, before a day rollover can
// discard invalid entries. Retired repositories remain chargeable until UTC
// midnight, so they need not occur in the current deployment manifest.
func (s *State) validateRepoSpend() error {
	if !validCost(s.Spent) {
		return errors.New("invalid daily spend")
	}
	var total float64
	seen := make(map[string]bool, len(s.RepoSpend))
	for name, cost := range s.RepoSpend {
		key := strings.ToLower(name)
		total += cost
		if !forge.ValidTarget(name, "main") || seen[key] || !validCost(cost) || !validCost(total) {
			return errors.New("invalid repository spend")
		}
		seen[key] = true
	}
	for _, t := range s.Tasks {
		if t == nil || !validCost(t.Cost) {
			return errors.New("invalid task spend")
		}
		for _, call := range t.Calls {
			if !validCost(call.Cost) {
				return errors.New("invalid model call spend")
			}
		}
	}
	return nil
}

// Earlier versions retained at most 100 calls per task. A task created today
// can safely contribute its full lifetime total. For older tasks, use only
// dated calls. Keep any larger persisted counters, including global spend
// whose originating repository cannot be recovered from legacy records.
func (e *Engine) restoreRepoSpend() error {
	if err := e.db.validateRepoSpend(); err != nil {
		return err
	}
	counts := make(map[string]float64, len(e.db.RepoSpend))
	for name, value := range e.db.RepoSpend {
		counts[strings.ToLower(name)] = value
	}
	start, err := time.Parse(time.DateOnly, e.db.Day)
	if err != nil {
		return errors.New("invalid repository accounting day")
	}
	end := start.Add(24 * time.Hour)
	today := func(at time.Time) bool { return !at.IsZero() && !at.Before(start) && at.Before(end) }
	observed := map[string]costSum{}
	observe := func(repo string, cost float64) {
		name := strings.ToLower(repo)
		s := observed[name]
		s.add(cost)
		observed[name] = s
	}
	for _, p := range e.db.Plans {
		if today(p.Call.Time) && p.Call.Cost > 0 {
			observe(p.Repo, p.Call.Cost)
		}
	}
	for _, t := range e.db.Tasks {
		var dated, datedElsewhere costSum
		for _, call := range t.Calls {
			if today(call.Time) {
				dated.add(call.Cost)
			} else if call.Estimated && !call.Time.IsZero() {
				// Use the UTC start time even when a restored host's clock
				// disagrees with the original task creation date.
				datedElsewhere.add(call.Cost)
			}
		}
		cost := dated.value()
		if !validCost(cost) || !validCost(datedElsewhere.value()) {
			return errors.New("invalid reconstructed task spend")
		}
		if today(t.Created) {
			cost = max(cost, t.Cost-datedElsewhere.value())
		}
		if cost > 0 {
			if !forge.ValidTarget(t.Repo, "main") {
				return errors.New("invalid repository for model charges")
			}
			observe(t.Repo, cost)
		}
	}
	for name, charges := range observed {
		counts[name] = max(counts[name], charges.value())
	}
	var sum costSum
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		sum.add(counts[name])
	}
	total := sum.value()
	if !validCost(total) {
		return errors.New("invalid reconstructed repository spend")
	}
	e.db.RepoSpend = counts
	e.db.Spent = max(e.db.Spent, total)
	return nil
}
