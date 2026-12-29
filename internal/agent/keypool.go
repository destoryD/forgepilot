package agent

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
)

// A pool belongs to one deployed provider. Keys never leave the agent
// transport and the client can be copied safely across concurrent requests.
type KeyPool struct {
	mu     sync.Mutex
	keys   []string
	health KeyHealth
}

// KeyHealth contains only ordinals and counters, never a credential,
// environment name, request body, response body or provider diagnostic.
type KeyHealth struct {
	Total, Preferred            int
	Rejected, Limited, Switches uint64
	LastRejected, LastLimited   int
}

func NewKeyPool(primary string, extra []string) (*KeyPool, error) {
	if len(extra) < 1 || len(extra) > 3 {
		return nil, errors.New("expected one to three extra model keys")
	}
	keys := append([]string{primary}, extra...)
	seen := map[string]bool{}
	for _, value := range keys {
		if len(value) < 8 || len(value) > 65536 || strings.IndexFunc(value, func(r rune) bool { return r < '!' || r > '~' }) >= 0 || seen[value] {
			return nil, errors.New("model keys must be distinct printable credentials of 8–65536 bytes")
		}
		seen[value] = true
	}
	return &KeyPool{keys: keys, health: KeyHealth{Total: len(keys), Preferred: 1}}, nil
}

func (p *KeyPool) Health() KeyHealth {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.health
}

func (p *KeyPool) observe(index int, err error, more bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.health.Preferred = index + 1
		return false
	}
	if IsAuthError(err) {
		p.health.Rejected++
		p.health.LastRejected = index + 1
	} else if errors.Is(err, statusError(http.StatusTooManyRequests)) {
		p.health.Limited++
		p.health.LastLimited = index + 1
	} else {
		return false
	}
	if more {
		p.health.Switches++
	}
	return more
}

// Retry only explicit pre-generation rejections. Network failures, 5xx,
// incomplete output and JSON errors can represent billable work. They must
// never trigger an extra same-provider generation under the same reserve.
func (c *Client) withKey(ctx context.Context, call func(key string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pool := c.KeyPool
	if pool == nil {
		return call(c.APIKey)
	}
	if len(pool.keys) == 0 || pool.keys[0] != c.APIKey {
		return errors.New("model credential set is unavailable")
	}
	first := pool.Health().Preferred - 1
	for n := range len(pool.keys) {
		if err := ctx.Err(); err != nil {
			return err
		}
		index := (first + n) % len(pool.keys)
		err := call(pool.keys[index])
		if !pool.observe(index, err, n+1 < len(pool.keys) && ctx.Err() == nil) {
			return err
		}
	}
	return errors.New("model credential set exhausted")
}
