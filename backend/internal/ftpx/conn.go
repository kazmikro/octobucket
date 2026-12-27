// Package ftpx talks FTP and FTPS for the ftp kind: connection tests, the
// files of a connection (source.Files) and rclone remotes for sync jobs.
package ftpx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/source"
)

const dialTimeout = 15 * time.Second

// features are what a server supports, as found when logging in.
type features struct {
	// mlsd: listings with exact times and hidden files.
	mlsd bool
	// mfmt sets modification times; without it, vsftpd sets them with
	// MDTM and arguments.
	mfmt bool
	mdtm bool
}

// endpoint is all a dial needs.
type endpoint struct {
	settings ftpkind.Settings
	password creds.Secret
	tls      *tls.Config
}

func newEndpoint(s ftpkind.Settings, password creds.Secret) (endpoint, error) {
	e := endpoint{settings: s, password: password}
	if s.TLS == ftpkind.TLSNone {
		return e, nil
	}
	cfg := &tls.Config{
		ServerName: s.Host,
		MinVersion: tls.VersionTLS12,
		// Servers such as vsftpd require the data connections to resume the
		// TLS session of the control connection.
		ClientSessionCache: tls.NewLRUClientSessionCache(8),
		InsecureSkipVerify: s.InsecureTLS, //nolint:gosec // the user's explicit choice
	}
	if s.CACert != "" {
		certs, err := source.ParseCACert(s.CACert)
		if err != nil {
			return endpoint{}, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		for _, c := range certs {
			pool.AddCert(c)
		}
		cfg.RootCAs = pool
	}
	e.tls = cfg
	return e, nil
}

func (e endpoint) user() string {
	if e.settings.User == "" {
		return ftpkind.AnonymousUser
	}
	return e.settings.User
}

// conn is a logged-in FTP connection. A canceled context aborts what it is
// doing by expiring the deadlines of its network connections; it is then
// broken and must not go back to a pool.
type conn struct {
	sc *ftp.ServerConn

	mu sync.Mutex
	// control and data are the raw connections under TLS; data is the one
	// of the latest transfer (an older one is closed already).
	control, data net.Conn
	aborted       bool
	usedAt        time.Time
}

// dial connects and logs in. feat, when not nil, picks the options for the
// server's features; a dial without them is the probe that finds them.
func dial(ctx context.Context, e endpoint, feat *features) (*conn, error) {
	c := &conn{}
	d := net.Dialer{Timeout: dialTimeout}
	dialFunc := func(network, addr string) (net.Conn, error) {
		c.mu.Lock()
		first := c.control == nil
		c.mu.Unlock()
		// Data connections are dialed later, under the context of another
		// operation, which aborts them through their deadlines.
		dctx := ctx
		if !first {
			dctx = context.Background()
		}
		raw, err := d.DialContext(dctx, network, addr)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		if first {
			c.control = raw
		} else {
			c.data = raw
		}
		c.mu.Unlock()
		// With a dial function of its own, the library leaves TLS to it, but
		// for the upgrade of an explicit control connection (AUTH TLS).
		if e.tls == nil || (first && e.settings.TLS == ftpkind.TLSExplicit) {
			return raw, nil
		}
		return tls.Client(raw, e.tls), nil
	}
	opts := []ftp.DialOption{
		ftp.DialWithDialFunc(dialFunc),
		// Off for the probe, so that SetTime is supported only with MFMT.
		ftp.DialWithWritingMDTM(feat != nil),
	}
	if feat != nil && !feat.mlsd {
		// LIST hides dot files without -a (vsftpd).
		opts = append(opts, ftp.DialWithForceListHidden(true))
	}
	switch e.settings.TLS {
	case ftpkind.TLSExplicit:
		opts = append(opts, ftp.DialWithExplicitTLS(e.tls))
	case ftpkind.TLSImplicit:
		opts = append(opts, ftp.DialWithTLS(e.tls))
	}
	stop := context.AfterFunc(ctx, c.abort)
	defer stop()
	sc, err := ftp.Dial(e.settings.Addr(), opts...)
	if err != nil {
		c.closeRaw()
		return nil, fmt.Errorf("connect to %s: %w", e.settings.Addr(), err)
	}
	c.sc = sc
	if err := sc.Login(e.user(), e.password.Reveal()); err != nil {
		_ = sc.Quit()
		return nil, fmt.Errorf("log in: %w", ctxErr(ctx, err))
	}
	c.usedAt = time.Now()
	return c, nil
}

// features reads what the server announced at login; only right for a
// connection of the probe.
func (c *conn) features() features {
	return features{
		mlsd: c.sc.IsTimePreciseInList(),
		mfmt: c.sc.IsSetTimeSupported(),
		mdtm: c.sc.IsGetTimeSupported(),
	}
}

// run calls fn with the context watching the connection.
func (c *conn) run(ctx context.Context, fn func(sc *ftp.ServerConn) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, c.abort)
	defer stop()
	return ctxErr(ctx, fn(c.sc))
}

func (c *conn) abort() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.aborted = true
	past := time.Unix(1, 0)
	for _, n := range []net.Conn{c.control, c.data} {
		if n != nil {
			_ = n.SetDeadline(past)
		}
	}
}

func (c *conn) broken() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.aborted
}

func (c *conn) closeRaw() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range []net.Conn{c.control, c.data} {
		if n != nil {
			_ = n.Close()
		}
	}
}

func (c *conn) close() {
	if c.sc == nil || c.broken() {
		c.closeRaw()
		return
	}
	c.mu.Lock()
	_ = c.control.SetDeadline(time.Now().Add(5 * time.Second))
	c.mu.Unlock()
	_ = c.sc.Quit()
	c.closeRaw()
}

// ctxErr prefers the context's error: an aborted operation fails with a
// network error that says nothing about why.
func ctxErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}
