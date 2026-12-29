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
	return more
}

// Retry only explicit pre-generation rejections. Network failures, 5xx,
// incomplete output and JSON errors can represent billable work. They must
// never trigger an extra same-provider generation under the same reserve.
func (c *Client) withKey(ctx context.Context, call func(key string) error) error {
	_, err := c.withKeyRetries(ctx, Profile{}, call)
	return err
}

// Complete normal rotation exactly once. Only a final explicit 429 can
// authorize additional sends, using that same credential. Keep the selected
// index local even if another task changes the preferred key while we wait.
func (c *Client) withKeyRetries(ctx context.Context, p Profile, call func(key string) error) (RetryCount, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	pool := c.KeyPool
	keys, first := []string{c.APIKey}, 0
	if pool != nil {
		if len(pool.keys) == 0 || pool.keys[0] != c.APIKey {
			return 0, errors.New("model credential set is unavailable")
		}
		keys, first = pool.keys, pool.Health().Preferred-1
	}
	var err error
	var index int
	for n := range len(keys) {
		if n > 0 && c.BeforeRetry != nil {
			// Rotation after rejection can be the first billable send.
			// The preceding request grants no authority for another.
			if err := c.BeforeRetry(ctx); err != nil {
				return 0, err
			}
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		index = (first + n) % len(keys)
		if n > 0 {
			pool.mu.Lock()
			pool.health.Switches++
			pool.mu.Unlock()
		}
		err = call(keys[index])
		if pool == nil || !pool.observe(index, err, n+1 < len(keys) && ctx.Err() == nil) {
			break
		}
	}
	var done RetryCount
	for done < p.RateLimitRetries && errors.Is(err, statusError(http.StatusTooManyRequests)) {
		if !waitForRetry(ctx, p, done, err) {
			if ctx.Err() != nil {
				return done, ctx.Err()
			}
			break
		}
		if c.BeforeRetry != nil {
			if err := c.BeforeRetry(ctx); err != nil {
				return done, err
			}
		}
		if err := ctx.Err(); err != nil {
			return done, err
		}
		done++
		err = call(keys[index])
		if pool != nil {
			pool.observe(index, err, false)
		}
	}
	return done, err
}
