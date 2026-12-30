package runner

import (
	"context"
	"errors"
	"sync"
	"time"
)

const checkTimeout = 5 * time.Second

// Only concurrent callers share a result. Neither success nor failure is
// retained once the check finishes.
type healthProbe struct {
	mu     sync.Mutex
	active *probeCall
}

type probeCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	err     error // published by closing done
}

func (s *service) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	p := &s.probe
	for {
		p.mu.Lock()
		if err := ctx.Err(); err != nil {
			p.mu.Unlock()
			return err
		}
		call := p.active
		if call != nil && call.waiters == 0 {
			// The last client left. Let Docker release the previous check
			// before starting another, but never reuse its cancelled result.
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-call.done:
				continue
			}
		}
		if call == nil {
			// The first request may end while other clients still need us.
			check, stop := context.WithTimeout(context.Background(), checkTimeout)
			call = &probeCall{done: make(chan struct{}), cancel: stop}
			p.active = call
			go p.run(check, call, s.check)
		}
		call.waiters++
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			p.mu.Lock()
			call.waiters--
			if call.waiters == 0 {
				call.cancel()
			}
			p.mu.Unlock()
			return ctx.Err()
		case <-call.done:
			if err := ctx.Err(); err != nil {
				return err
			}
			return call.err
		}
	}
}

func (p *healthProbe) run(ctx context.Context, call *probeCall, check func(context.Context) error) {
	defer func() {
		// This worker is outside net/http's panic boundary.
		if recover() != nil {
			call.err = errors.New("runner health check failed")
		}
		if ctx.Err() != nil {
			call.err = ctx.Err()
		}
		call.cancel()
		p.mu.Lock()
		p.active = nil
		close(call.done)
		p.mu.Unlock()
	}()
	call.err = check(ctx)
}

// Called after startup fails or the HTTP server stops accepting clients.
// A cancelled request may have returned before Docker reaped its child.
func (p *healthProbe) stop() {
	p.mu.Lock()
	call := p.active
	p.mu.Unlock()
	if call != nil {
		call.cancel()
		select {
		case <-call.done:
		case <-time.After(checkTimeout):
		}
	}
}
