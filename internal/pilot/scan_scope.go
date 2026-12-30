package pilot

import (
	"context"
	"errors"
	"slices"
)

// ScanScope is a precondition, never a source of permissions or scan targets.
type ScanScope struct {
	Repositories []string `json:"repositories"`
	Sources      []string `json:"sources"`
}

type scanGuard struct {
	actor AccessEntry
	scope ScanScope
}

var ErrScanScopeChanged = errors.New("扫描范围已变化，请刷新后重新确认")

func (e *Engine) ScanWithScope(ctx context.Context, actor AccessEntry, only, repo string, expected ScanScope) (int, error) {
	return e.manualScan(ctx, only, repo, &scanGuard{actor, expected})
}

func sameScanSet(actual, expected []string) bool {
	return len(actual) > 0 && len(actual) == len(expected) &&
		slices.Equal(slices.Sorted(slices.Values(actual)), slices.Sorted(slices.Values(expected)))
}

// The caller holds the scan mutex. Resolve the exact lists once, under the
// configuration lock, and use that snapshot for every read in this scan.
func (e *Engine) scanSettings(only, repo string, guard *scanGuard) (Config, []string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if guard != nil {
		if _, err := e.scanAccessLocked(guard.actor, repo); err != nil {
			return Config{}, nil, err
		}
	} else if e.db.needsReview() {
		return Config{}, nil, ErrRestoreRequired
	}
	cfg := e.cfg
	kinds, err := cfg.scanKinds(only, repo)
	if err != nil {
		if guard != nil {
			err = ErrScanScopeChanged
		}
		return Config{}, nil, err
	}
	cfg.Repos = nil
	for _, r := range e.cfg.Repos {
		if (repo == "" || repo == r.Name) && !slices.Contains(cfg.Disabled, r.Name) {
			cfg.Repos = append(cfg.Repos, r)
		}
	}
	if guard != nil {
		if cfg.Mode == "demo" {
			// The offline dashboard offers file scanners only. It cannot
			// read GitHub Issues or CI even if listed in the configuration.
			kinds = slices.DeleteFunc(slices.Clone(kinds), func(k string) bool { return !fileScanner(k) })
		}
		names := make([]string, len(cfg.Repos))
		for i, r := range cfg.Repos {
			names[i] = r.Name
		}
		if !sameScanSet(names, guard.scope.Repositories) || !sameScanSet(kinds, guard.scope.Sources) {
			return Config{}, nil, ErrScanScopeChanged
		}
	}
	return cfg, kinds, nil
}
