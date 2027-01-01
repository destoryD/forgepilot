package pilot

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

// Only this summary is returned by the administrator's history endpoint.
// Requests and raw idempotency keys are never stored. Drafts may include
// paraphrases of the brief and have the same privacy requirements as tasks.
const planHistoryLimit = 64

type PlanRecord struct {
	Rejection planRejection `json:"rejection,omitempty"`
	Repo      string        `json:"repo"`
	Estimate  float64       `json:"estimate_usd"`
	Estimated bool          `json:"estimated"`
	Call      CallRecord    `json:"call"`
}
type planReceipt struct {
	PlanRecord
	Key     string     `json:"key_digest"`
	Request string     `json:"request_digest"`
	Steps   []GoalStep `json:"steps,omitempty"`
}

// Missing numbers and JSON null otherwise decode to the same Go zero as a
// verified free request. Require explicit evidence only on marked receipts.
func (p *planReceipt) UnmarshalJSON(raw []byte) error {
	type stored planReceipt
	var v stored
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if v.Rejection != "" {
		var fields struct {
			Estimated *bool                      `json:"estimated"`
			Call      map[string]json.RawMessage `json:"call"`
		}
		var usage map[string]*int
		if json.Unmarshal(raw, &fields) != nil || fields.Estimated == nil ||
			fields.Call["cost_usd"] == nil || json.Unmarshal(fields.Call["usage"], &usage) != nil ||
			usage["prompt_tokens"] == nil || usage["completion_tokens"] == nil {
			return errors.New("missing planning rejection accounting")
		}
		for _, key := range []string{"cost_usd", "cache_read_usd", "cache_write_usd", "estimated", "fallback"} {
			if string(fields.Call[key]) == "null" {
				return errors.New("invalid planning rejection accounting")
			}
		}
		for _, count := range usage {
			if count == nil {
				return errors.New("invalid planning rejection usage")
			}
		}
	}
	*p = planReceipt(v)
	return nil
}

// Persist a closed reason code, never the gateway body or diagnostics.
type planRejection string

const (
	planBinding         planRejection = "binding"
	planRequestRejected planRejection = "request"
	planUnavailable     planRejection = "unavailable"
)

func (r planRejection) reason() error {
	switch r {
	case planBinding:
		return agent.ErrSDKBindingMismatch
	case planRequestRejected:
		return agent.ErrSDKRejected
	case planUnavailable:
		return agent.ErrSDKUnavailable
	default:
		return nil
	}
}

func (r *planRejection) UnmarshalJSON(raw []byte) error {
	var value string
	if json.Unmarshal(raw, &value) != nil || planRejection(value).reason() == nil {
		return errors.New("invalid planning rejection")
	}
	*r = planRejection(value)
	return nil
}

// CheckPlanRejections checks that the target reader preserves the reason for
// a free rejection. An older reader may accept the state but drop the field.
func CheckPlanRejections(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errors.New("unreadable state or mode mismatch")
	}
	if err := e.validateState(); err != nil {
		return err
	}
	for _, p := range e.db.Plans {
		if p.Rejection != "" {
			return nil
		}
	}
	return errors.New("no planning rejection requiring preservation")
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
		if p.Rejection != "" && (s.Schema < 10 || p.Rejection.reason() == nil || c.Status != "failed" ||
			p.Estimated || c.Estimated || c.Cost != 0 || c.CacheReadUSD != 0 || c.CacheWriteUSD != 0 || c.Usage != (agent.Usage{})) {
			return invalid
		}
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
