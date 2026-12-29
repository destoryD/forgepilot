package pilot

import "crypto/rand"

// A generation is process-local. Invalidate under the same lock as mutations.
// Waiters share a channel, so a slow browser cannot block a worker or grow a log.
type revisionPulse struct {
	tag  string
	next chan struct{}
}

func (e *Engine) invalidateView() {
	if e.revisionPulse.next != nil {
		close(e.revisionPulse.next)
	}
	e.revisionPulse = revisionPulse{tag: `"` + rand.Text() + `"`, next: make(chan struct{})}
}

// Changes returns a point-in-time generation and its invalidation notification.
// Only the opaque tag is exposed to the event feed, never task or user data.
func (e *Engine) Changes() (string, <-chan struct{}) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	return e.revisionPulse.tag, e.revisionPulse.next
}

// ViewSince avoids serializing the entire history for idle browser polls.
func (e *Engine) ViewSince(prior string) (string, []byte, error) {
	return e.ViewFor(AdminEntry(), prior)
}

func (e *Engine) ViewFor(actor AccessEntry, prior string) (string, []byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.day()
	tag := e.revisionPulse.tag
	if actor.Restricted() {
		tag = actor.ViewTag(tag)
	}
	if tag != "" && prior == tag {
		return tag, nil, nil
	}
	body, err := e.viewLocked(actor)
	return tag, body, err
}
