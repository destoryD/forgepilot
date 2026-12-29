package pilot

import (
	"errors"
	"regexp"
	"time"
)

const (
	maxWebhookHistory  = 256
	maxWebhookQueue    = 32
	maxWebhookAttempts = 3
)

var (
	ErrWebhookBusy       = errors.New("webhook queue full")
	ErrWebhookStorage    = errors.New("webhook storage unavailable")
	ErrWebhookInvalid    = errors.New("invalid webhook delivery")
	deliveryPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	webhookDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// WebhookSignal contains only routing metadata parsed after signature verification.
// No user-authored text or payload-supplied API URLs can reach a task through it.
type WebhookSignal struct {
	ID, Digest, Repo    string
	Kind                string // issue, ci or pr
	Number              int
	HeadSHA, HeadBranch string
	Failed              bool
}

// WebhookDelivery persists only the deduplication keys and local, allowlisted
// target. A PR signal can never widen to a sync of all pull requests.
type WebhookDelivery struct {
	ID       string    `json:"id"`
	Digest   string    `json:"digest"`
	Repo     string    `json:"repo"`
	Base     string    `json:"base"`
	Kind     string    `json:"kind"`
	TaskID   string    `json:"task_id,omitempty"`
	Status   string    `json:"status"`
	Received time.Time `json:"received_at"`
	Attempts int       `json:"attempts"`
	Next     time.Time `json:"next_run"`
}

func (d WebhookDelivery) active() bool {
	return d.Status == "pending" || d.Status == "running"
}
