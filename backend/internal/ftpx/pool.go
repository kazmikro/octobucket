package ftpx

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"
)

// Limits of a pool.
const (
	// maxConns is per connection to a server: one FTP session moves one file
	// at a time, and servers limit sessions per address (vsftpd: 50, often
	// configured lower).
	maxConns = 4
	// idleCheck is the idle time after which a session is checked with NOOP
	// before it is used again; servers drop idle sessions.
	idleCheck = 30 * time.Second
	// idleMax is the idle time after which a session is not reused at all.
	idleMax = 5 * time.Minute
)

var errPoolClosed = errors.New("ftp connection pool closed")

// pool keeps the logged-in sessions of one connection to a server, and what
// the server supports.
type pool struct {
	ep endpoint
	// slots is a counting semaphore of maxConns: a slot per open session.
	slots chan struct{}

	mu     sync.Mutex
	idle   []*conn
	feat   *features
	base   string
	closed bool
	// retired: the connection changed or is gone. Who holds the pool still
	// gets sessions, but none is kept idle.
	retired bool
}

func newPool(ep endpoint) *pool {
	return &pool{ep: ep, slots: make(chan struct{}, maxConns)}
}

// probe logs in once to learn the server's features and the folder the
// connection starts in, unless done before.
func (p *pool) probe(ctx context.Context) (features, string, error) {
	p.mu.Lock()
	if p.feat != nil {
		defer p.mu.Unlock()
		return *p.feat, p.base, nil
	}
	p.mu.Unlock()
	if err := p.take(ctx); err != nil {
		return features{}, "", err
	}
	defer p.give()
	c, err := dial(ctx, p.ep, nil)
	if err != nil {
		return features{}, "", err
	}
	defer c.close()
	f := c.features()
	base := p.ep.settings.Root
	if base == "" {
		err = c.run(ctx, func(sc *ftp.ServerConn) error {
			var err error
			base, err = sc.CurrentDir()
			return err
		})
		if err != nil {
			return features{}, "", mapErr(err, nil)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.feat, p.base = &f, base
	return f, base, nil
}

// get returns a session of the pool, logging in a new one where none is idle.
func (p *pool) get(ctx context.Context) (*conn, error) {
	feat, _, err := p.probe(ctx)
	if err != nil {
		return nil, err
	}
	for {
		c, err := p.popIdle()
		if err != nil {
			return nil, err
		}
		if c == nil {
			break
		}
		if time.Since(c.usedAt) < idleCheck || c.run(ctx, (*ftp.ServerConn).NoOp) == nil {
			return c, nil
		}
		c.close()
		p.give()
	}
	if err := p.take(ctx); err != nil {
		return nil, err
	}
	c, err := dial(ctx, p.ep, &feat)
	if err != nil {
		p.give()
		return nil, err
	}
	return c, nil
}

// popIdle takes the most recently used idle session, closing those idle for
// too long; nil when none is left.
func (p *pool) popIdle() (*conn, error) {
	var stale []*conn
	defer func() {
		for _, c := range stale {
			c.close()
			p.give()
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errPoolClosed
	}
	for len(p.idle) > 0 {
		c := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		if time.Since(c.usedAt) < idleMax {
			return c, nil
		}
		stale = append(stale, c)
	}
	return nil, nil
}

// put returns a session to the pool; a broken one (failed or aborted
// operation) is closed.
func (p *pool) put(c *conn, healthy bool) {
	p.mu.Lock()
	keep := healthy && !p.closed && !p.retired && !c.broken()
	if keep {
		c.usedAt = time.Now()
		p.idle = append(p.idle, c)
	}
	p.mu.Unlock()
	if !keep {
		c.close()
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

func (p *pool) end(idle []*conn) {
	for _, c := range idle {
		c.close()
		p.give()
	}
}
