package pilot

import (
	"cmp"
	"slices"
)

// Model is a currently visible binding, or empty for all other history.
// Do not reflect arbitrary historical IDs, removed models or catalog entries.
type ProviderModelUsage struct {
	Model string        `json:"model"`
	Usage ProviderUsage `json:"usage"`
}

type providerRollup struct {
	total  providerTotals
	models map[string]*providerTotals
	first  *providerTotals
	split  bool
}

// Bound the number of groups by the current configuration. Multiple roles,
// routes, fallback bindings and goal plans may use the exact same model.
func newProviderRollup(p *ProviderSummary) *providerRollup {
	r := &providerRollup{}
	if p.CheckBlocked {
		return r
	}
	r.models = map[string]*providerTotals{"": {}}
	for _, binding := range p.Bindings {
		name := binding.Model
		if name != hiddenProviderLabel && r.models[name] == nil {
			r.models[name] = &providerTotals{}
		}
	}
	return r
}

func (r *providerRollup) add(c *CallRecord, planning, estimated bool) {
	target := &r.total
	// One active model (including the pooled history group) is common.
	// Share all samples and percentiles until a different group appears.
	if r.models != nil {
		group := r.models[c.Model]
		if group == nil {
			group = r.models[""]
		}
		if r.total.usage.Calls == 0 {
			r.first = group
		} else if !r.split && group != r.first {
			*r.first = r.total
			r.total.durations = nil
			r.split = true
		}
		if r.split {
			target = group
			group.usage.record(c, planning, estimated)
		}
	}
	if r.total.usage.record(c, planning, estimated) {
		target.durations = append(target.durations, c.Duration)
	}
}

func (r *providerRollup) fill(p *ProviderSummary) {
	// Keep a single growing slice per group. Only a mixed provider needs a
	// pooled sample for percentiles, whose exact size is known by now.
	if r.split {
		n := 0
		for _, group := range r.models {
			n += len(group.durations)
		}
		r.total.durations = make([]int64, 0, n)
		for _, group := range r.models {
			r.total.durations = append(r.total.durations, group.durations...)
		}
	}
	p.Usage = r.total.result()
	for model, group := range r.models {
		if !r.split && group == r.first && p.Usage.Calls > 0 {
			p.ModelUsage = append(p.ModelUsage, ProviderModelUsage{model, p.Usage})
		} else if group.usage.Calls > 0 {
			p.ModelUsage = append(p.ModelUsage, ProviderModelUsage{model, group.result()})
		}
	}
	slices.SortFunc(p.ModelUsage, func(a, b ProviderModelUsage) int {
		if a.Model == "" || b.Model == "" {
			return cmp.Compare(b.Model, a.Model)
		}
		return cmp.Or(cmp.Compare(b.Usage.Calls, a.Usage.Calls), cmp.Compare(a.Model, b.Model))
	})
}
