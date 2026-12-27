package sftpx

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Limits of a pool.
const (
	// maxConns is per connection to a server: each session is an SSH
	// connection of its own with one SFTP channel (see pool).
	maxConns = 4
	// idleCheck is the idle time after which a session is checked with a
	// request before it is used again; servers and routers drop idle
	// connections.
	idleCheck = 30 * time.Second
	// idleMax is the idle time after which a session is not reused at all.
	idleMax = 5 * time.Minute
)

var errPoolClosed = errors.New("sftp connection pool closed")

// pool keeps the logged-in sessions of one connection to a server and the
// folder its paths start in.
//
// A session is an SSH connection with one SFTP channel, not one channel of
// several on a shared connection: aborting an operation (a canceled
// transfer) expires the deadline of its TCP connection, which must not take
// the other operations with it, and a connection that died is found and
// dropped by itself. It also keeps clear of the server's MaxSessions (10
// channels per connection with OpenSSH); maxConns stays far below its
// MaxStartups (10 logins at a time).
type pool struct {
	ep endpoint
	// dial opens a session and alive checks an idle one: the protocol's,
	// replaced in the tests of the pool.
	dial  func(ctx context.Context, e endpoint) (*session, error)
	alive func(ctx context.Context, s *session) bool
	// slots is a counting semaphore of maxConns: a slot per open session.
	slots chan struct{}

	mu     sync.Mutex
	idle   []*session
	base   string
	probed bool
	closed bool
	// retired: the connection changed or is gone. Who holds the pool still
	// gets sessions, but none is kept idle.
	retired bool
}

func newPool(ep endpoint) *pool {
	return &pool{ep: ep, dial: dial, alive: alive, slots: make(chan struct{}, maxConns)}
}

// probe logs in once to learn the folder the connection starts in, unless
// done before. The session it opens goes to the pool.
func (p *pool) probe(ctx context.Context) (string, error) {
	p.mu.Lock()
	if p.probed {
		defer p.mu.Unlock()
		return p.base, nil
	}
	p.mu.Unlock()
	s, err := p.get(ctx)
	if err != nil {
		return "", err
	}
	return p.baseOf(ctx, s)
}

// baseOf finds the base folder on s, the first session of the pool, and
// puts s back.
func (p *pool) baseOf(ctx context.Context, s *session) (string, error) {
	base := p.ep.settings.Root
	var err error
	if base == "" {
		base, err = realPath(ctx, s, ".")
	}
	p.put(s, healthy(err))
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.base, p.probed = base, true
	return base, nil
}

// get returns a session of the pool, logging in a new one where none is idle.
func (p *pool) get(ctx context.Context) (*session, error) {
	for {
		s, err := p.popIdle()
		if err != nil {
			return nil, err
		}
		if s == nil {
			break
		}
		if time.Since(s.usedAt) < idleCheck || p.alive(ctx, s) {
			return s, nil
		}
		s.close()
		p.give()
	}
	if err := p.take(ctx); err != nil {
		return nil, err
	}
	s, err := p.dial(ctx, p.ep)
	if err != nil {
		p.give()
		return nil, dialError(err)
	}
	return s, nil
}

// popIdle takes the most recently used idle session, closing those idle for
// too long; nil when none is left.
func (p *pool) popIdle() (*session, error) {
	var stale []*session
	defer func() {
		for _, s := range stale {
			s.close()
			p.give()
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errPoolClosed
	}
	for len(p.idle) > 0 {
		s := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		if time.Since(s.usedAt) < idleMax {
			return s, nil
		}
		stale = append(stale, s)
	}
	return nil, nil
}

// put returns a session to the pool; a broken one (failed or aborted
// operation) is closed.
func (p *pool) put(s *session, healthy bool) {
	p.mu.Lock()
	keep := healthy && !p.closed && !p.retired && !s.broken()
	if keep {
		s.usedAt = time.Now()
		p.idle = append(p.idle, s)
	}
	p.mu.Unlock()
	if !keep {
		s.close()
		p.give()
	}
}

func (p *pool) take(ctx context.Context) error {
	select {
	case p.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pool) give() { <-p.slots }

// close ends the idle sessions; sessions in use end when they are put back.
func (p *pool) close() {
	p.mu.Lock()
	idle := p.idle
	p.idle, p.closed = nil, true
	p.mu.Unlock()
	p.end(idle)
}

// retire ends the idle sessions and every session put back from now on,
// but lets work under way go on: it can still get sessions.
func (p *pool) retire() {
	p.mu.Lock()
	idle := p.idle
	p.idle, p.retired = nil, true
	p.mu.Unlock()
	p.end(idle)
}

func (p *pool) end(idle []*session) {
	for _, s := range idle {
		s.close()
		p.give()
	}
}
