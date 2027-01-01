package pilot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"forgepilot/internal/forge"
	"forgepilot/internal/observability"
)

// EnableWebhooks is a startup-only deployment option. A restored state file
// alone must never turn on the receiver or its worker.
func (e *Engine) EnableWebhooks() {
	e.webhookEnabled = e.defaults.Mode == "live"
}

func (e *Engine) WebhooksEnabled() bool { return e.webhookEnabled }

func (e *Engine) validateWebhooks() error {
	if len(e.db.Webhooks) > maxWebhookHistory || len(e.db.Webhooks) != 0 && e.db.Mode != "live" {
		return ErrWebhookInvalid
	}
	ids, bodies := map[string]bool{}, map[string]bool{}
	active := 0
	for i := range e.db.Webhooks {
		d := &e.db.Webhooks[i]
		if !deliveryPattern.MatchString(d.ID) || !webhookDigestPattern.MatchString(d.Digest) || ids[d.ID] || bodies[d.Digest] ||
			!forge.ValidTarget(d.Repo, d.Base) || d.Received.IsZero() || d.Attempts < 0 || d.Attempts > maxWebhookAttempts {
			return ErrWebhookInvalid
		}
		ids[d.ID], bodies[d.Digest] = true, true
		switch d.Kind {
		case "issue", "ci":
			if d.TaskID != "" {
				return ErrWebhookInvalid
			}
		case "pr":
			if d.TaskID == "" || len(d.TaskID) > 128 {
				return ErrWebhookInvalid
			}
		default:
			return ErrWebhookInvalid
		}
		switch d.Status {
		case "running":
			if d.Attempts == 0 {
				return ErrWebhookInvalid
			}
			// Reads can be retried after a crash. Scans deduplicate by source
			// key, and a sync only operates on a still-open local PR.
			d.Status = "pending"
			if d.Attempts == maxWebhookAttempts {
				d.Status = "failed"
			}
		case "pending":
			if d.Attempts == maxWebhookAttempts {
				return ErrWebhookInvalid
			}
		case "ok", "failed", "unavailable", "coalesced":
		default:
			return ErrWebhookInvalid
		}
		if d.active() {
			active++
			if active > maxWebhookQueue {
				return ErrWebhookInvalid
			}
		}
	}
	return nil
}

// webhookTarget binds a verified signal to local configuration. Treat a check
// on a managed PR as a sync, never as a failure on the base branch.
func (e *Engine) webhookTarget(s WebhookSignal) (WebhookDelivery, bool) {
	if s.Kind != "issue" && s.Kind != "ci" && s.Kind != "pr" {
		return WebhookDelivery{}, false
	}
	i := slices.IndexFunc(e.cfg.Repos, func(r Repo) bool { return strings.EqualFold(r.Name, s.Repo) })
	if i < 0 {
		return WebhookDelivery{}, false
	}
	r := e.cfg.Repos[i]
	if !forge.ValidTarget(s.Repo, r.Base) || e.disabled(r.Name) {
		return WebhookDelivery{}, false
	}
	d := WebhookDelivery{ID: s.ID, Digest: s.Digest, Repo: r.Name, Base: r.Base, Kind: s.Kind, Received: now(), Status: "pending"}
	if s.Kind == "ci" || s.Kind == "pr" {
		for _, t := range e.db.Tasks {
			if t.Repo != r.Name || t.Base != r.Base || t.Status != "pr_open" || t.Number <= 0 {
				continue
			}
			if s.Kind == "pr" && t.Number == s.Number || s.Kind == "ci" && s.HeadSHA != "" && t.Head == s.HeadSHA {
				d.Kind, d.TaskID = "pr", t.ID
				break
			}
		}
		if d.Kind == "ci" && (!s.Failed || s.HeadBranch != r.Base) {
			return d, false
		}
	}
	return d, e.webhookAvailable(d)
}

func (e *Engine) webhookAvailable(d WebhookDelivery) bool {
	r, ok := e.cfg.repo(d.Repo)
	if !ok || r.Base != d.Base || e.disabled(d.Repo) {
		return false
	}
	switch d.Kind {
	case "issue", "ci":
		return slices.Contains(e.cfg.Scanners, d.Kind)
	case "pr":
		if d.TaskID == "" {
			return false
		}
		t := e.find(d.TaskID)
		return t != nil && t.Repo == d.Repo && t.Base == d.Base && t.Status == "pr_open" && t.Number > 0
	}
	return false
}

// AcceptWebhook acknowledges only after durable admission. Return the same
// success for ignored, duplicate and accepted deliveries to avoid exposing
// repository membership. Delivery IDs are headers outside the signed bytes,
// so suppress repeats of the same signed body under a different ID as well.
func (e *Engine) AcceptWebhook(s WebhookSignal) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.db.needsReview() {
		return ErrRestoreRequired
	}
	if !e.webhookEnabled || e.cfg.Mode != "live" {
		return nil
	}
	if !deliveryPattern.MatchString(s.ID) || !webhookDigestPattern.MatchString(s.Digest) {
		return ErrWebhookInvalid
	}
	if e.fault != nil {
		return ErrWebhookStorage
	}
	d, ok := e.webhookTarget(s)
	if !ok {
		return nil
	}
	n, evict := 0, -1
	for i, old := range e.db.Webhooks {
		if old.ID == s.ID || old.Digest == s.Digest {
			return nil
		}
		if old.active() {
			n++
			if old.Status == "pending" && old.Repo == d.Repo && old.Base == d.Base && old.Kind == d.Kind && old.TaskID == d.TaskID {
				d.Status = "coalesced"
			}
		} else if evict < 0 {
			evict = i
		}
	}
	if n >= maxWebhookQueue && d.active() {
		return ErrWebhookBusy
	}
	old := e.db.Webhooks
	next := slices.Clone(old)
	if len(next) >= maxWebhookHistory {
		if evict < 0 {
			return ErrWebhookBusy
		}
		next = slices.Delete(next, evict, evict+1)
	}
	e.db.Webhooks = append(next, d)
	if e.save() != nil {
		e.db.Webhooks = old
		return ErrWebhookStorage
	}
	return nil
}

func (e *Engine) runWebhooks(ctx context.Context) {
	for ctx.Err() == nil {
		e.webhookStep(ctx)
		if !sleep(ctx, time.Second) {
			return
		}
	}
}

func (e *Engine) claimWebhook(ctx context.Context) (WebhookDelivery, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.webhookEnabled || e.cfg.Mode != "live" || ctx.Err() != nil || e.db.Paused || e.fault != nil {
		return WebhookDelivery{}, false
	}
	for i := range e.db.Webhooks {
		d := &e.db.Webhooks[i]
		if d.Status != "pending" || d.Next.After(now()) {
			continue
		}
		d.Next = time.Time{}
		if !e.webhookAvailable(*d) {
			d.Status = "unavailable"
		} else if until := githubRetryAt(e.githubLimit()); !until.IsZero() {
			d.Next = until
		} else {
			d.Status = "running"
			d.Attempts++
		}
		if e.save() != nil {
			return WebhookDelivery{}, false
		}
		return *d, d.Status == "running"
	}
	return WebhookDelivery{}, false
}

func (e *Engine) webhookStep(ctx context.Context) {
	d, ok := e.claimWebhook(ctx)
	if !ok {
		return
	}
	var err error
	if d.Kind == "pr" {
		err = e.SyncPRs(ctx, d.TaskID)
	} else {
		_, err = e.automaticScan(ctx, d.Kind, d.Repo, nil)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// Concurrent admissions may have compacted the history during I/O.
	for i := range e.db.Webhooks {
		cur := &e.db.Webhooks[i]
		if cur.ID != d.ID || cur.Status != "running" {
			continue
		}
		until := githubRetryAt(err)
		switch {
		case err == nil:
			cur.Status = "ok"
		case !until.IsZero():
			cur.Attempts--
			cur.Status = "pending"
			cur.Next = until
		case ctx.Err() != nil:
			cur.Attempts--
			cur.Status = "pending"
		case cur.Attempts < maxWebhookAttempts && !errors.Is(err, quota):
			cur.Status = "pending"
			cur.Next = now().Add([]time.Duration{5 * time.Second, 30 * time.Second}[cur.Attempts-1])
		default:
			cur.Status = "failed"
			observability.Record(observability.WebhookFailed)
		}
		_ = e.save()
		return
	}
}
