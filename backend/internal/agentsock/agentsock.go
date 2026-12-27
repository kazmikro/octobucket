// Package agentsock is the local socket a running backend serves further
// clients on (octod mcp), next to the client that started it: only one
// backend can hold a config directory.
package agentsock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// File is the socket in the config directory.
const File = "agent.sock"

// Listener accepts clients until it is closed.
type Listener struct {
	ln     net.Listener
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Listen serves every client of the socket in dir with serve, which must
// return when its context ends. The caller holds the lock of dir
// (config.LockDir): a socket found there was left by a backend that is gone.
func Listen(dir string, serve func(ctx context.Context, conn net.Conn)) (*Listener, error) {
	path := filepath.Join(dir, File)
	if err := removeStale(path); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen for agents: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("restrict the agent socket: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &Listener{ln: ln, cancel: cancel}
	l.wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			l.wg.Go(func() {
				defer conn.Close()
				serve(ctx, conn)
			})
		}
	})
	return l, nil
}

// Close stops accepting, ends the clients and waits for them.
func (l *Listener) Close() error {
	err := l.ln.Close()
	l.cancel()
	l.wg.Wait()
	return err
}

// Dial connects to the backend that holds dir; an error when none listens.
func Dial(ctx context.Context, dir string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", filepath.Join(dir, File))
}

func removeStale(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look at the agent socket: %w", err)
	}
	if info.Mode()&fs.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove the old agent socket: %w", err)
	}
	return nil
}
