package pilot

import (
	"errors"
	"strings"
	"time"

	"forgepilot/internal/forge"
)

// Only this summary is returned by the administrator's history endpoint.
// Requests and raw idempotency keys are never stored. Drafts may include
// paraphrases of the brief and have the same privacy requirements as tasks.
const planHistoryLimit = 64

type PlanRecord struct {
	Repo      string     `json:"repo"`
	Estimate  float64    `json:"estimate_usd"`
	Estimated bool       `json:"estimated"`
	Call      CallRecord `json:"call"`
}
type planReceipt struct {
	PlanRecord
	Key     string     `json:"key_digest"`
	Request string     `json:"request_digest"`
	Steps   []GoalStep `json:"steps,omitempty"`
}

func (e *Engine) PlanHistory() []PlanRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]PlanRecord, len(e.db.Plans))
	cache := publicTextCache{}
	for i, p := range e.db.Plans {
		out[i] = p.PlanRecord
		out[i].Call = cache.call(e, p.Call)
	}
	return out
}

func (s *State) validatePlans() error {
	invalid := errors.New("invalid goal planning receipt")
	if len(s.Plans) > planHistoryLimit || len(s.Plans) > 0 && (s.Mode != "live" || s.Schema < 3) {
		return invalid
	}
	seen := map[string]bool{}
	for i, p := range s.Plans {
		c := p.Call
		if seen[p.Key] || !accessDigest.MatchString(p.Key) || !accessDigest.MatchString(p.Request) ||
			!forge.ValidTarget(p.Repo, "main") || !validCost(p.Estimate) || p.Estimate <= 0 ||
			c.Name != "规划" || c.Stage != "goal" || c.Attempt != 1 || c.Fallback || bool(c.ReviewRejected) || c.GoalContextFiles != 0 || c.RateLimitRetries != 0 || c.Duration < 0 || c.Time.IsZero() ||
			!goalField(c.Model, 256, false) || strings.TrimSpace(c.Model) == "" || !goalField(c.Provider, 32, false) || c.Provider == "" ||
			c.Usage != c.Usage.Normalized() || !validCost(c.Cost) || !validCost(c.CacheReadUSD) || !validCost(c.CacheWriteUSD) {
			return invalid
		}
		seen[p.Key] = true
		if c.Status != "ok" && len(p.Steps) != 0 {
			return invalid
		}
		switch c.Status {
		case "running":
			if i != 0 || c.Cost != 0 || p.Estimated {
				return invalid
			}
		case "interrupted":
			if c.Cost != p.Estimate || !p.Estimated {
				return invalid
			}
		case "failed":
		case "ok":
			if _, err := normalizePlan(GoalRequest{Title: "check", Steps: p.Steps}); err != nil {
				return invalid
			}
		default:
			return invalid
		}
	}
	return nil
}

// A crash between committing a request and receiving its bill is ambiguous.
// Consume the estimate for the admission day once. Never replay the POST.
func (e *Engine) recoverPlan() {
	if len(e.db.Plans) == 0 || e.db.Plans[0].Call.Status != "running" {
		return
	}
	p := &e.db.Plans[0]
	p.Estimated = true
	p.Call.Status = "interrupted"
	p.Call.Cost = p.Estimate
	if p.Call.Time.UTC().Format(time.DateOnly) == e.db.Day {
		e.db.Spent += p.Estimate
		e.trackRepoSpend(p.Repo, p.Estimate)
		if e.db.RoleSpend == nil {
			e.db.RoleSpend = make(map[string]float64)
		}
		e.db.RoleSpend["planner"] += p.Estimate
	}
}
