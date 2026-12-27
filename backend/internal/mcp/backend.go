package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"octobucket/backend/internal/agentsock"
	"octobucket/backend/internal/config"
	"octobucket/backend/internal/rpc"
)

const (
	// idleAfter is how long a backend started here outlives the last call:
	// it holds the config directory, so the application cannot start.
	idleAfter = 15 * time.Second
	// connectFor covers a backend that holds the directory but does not
	// listen yet (starting) or no longer (stopping).
	connectFor   = 5 * time.Second
	connectEvery = 200 * time.Millisecond
	// stopFor is how long a backend may clean up (docs/rpc.md, Lifecycle).
	stopFor = 45 * time.Second
)

var errNoSocket = errors.New("Octobucket is running but does not accept agents: " +
	"ask the user to restart it (or, on macOS, to quit it) and try again")

var errAlreadyRunning = errors.New("another backend holds the config directory")

// caller is what the tools need of the backend.
type caller interface {
	Call(ctx context.Context, method string, params, out any) error
	// Earlier are the operations of backends started here that ended since.
	Earlier() earlierOperations
}

// earlierOperations were finished when the backend that ran them ended; it
// took its lists with it.
type earlierOperations struct {
	Transfers []json.RawMessage `json:"transfers,omitempty"`
	Copies    []json.RawMessage `json:"copies,omitempty"`
}

// Backend reaches the backend that holds the config directory: the one of
// the running application through its socket, else one it starts itself and
// ends when idle.
type Backend struct {
	dir     string
	command func() *exec.Cmd
	client  string
	log     *slog.Logger
	idle    time.Duration

	mu      sync.Mutex
	link    *link
	calls   int
	timer   *time.Timer
	earlier earlierOperations
	closed  bool
}

var _ caller = (*Backend)(nil)

type link struct {
	*rpc.Client

	// own is whether the backend was started here.
	own bool
}

// NewBackend connects on the first call. command makes the command of a
// backend of dir speaking the protocol over stdin and stdout.
func NewBackend(dir, version string, command func() *exec.Cmd, log *slog.Logger) *Backend {
	return &Backend{
		dir: dir, command: command, client: "octobucket-mcp/" + version, log: log, idle: idleAfter,
	}
}

// Call calls a method agents may call (Allows).
func (b *Backend) Call(ctx context.Context, method string, params, out any) error {
	if !Allows(method) {
		return fmt.Errorf("%s is not a method for agents", method)
	}
	l, err := b.acquire(ctx)
	if err != nil {
		return err
	}
	defer b.release()
	return l.Call(ctx, method, params, out)
}

func (b *Backend) Earlier() earlierOperations {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.earlier
}

func (b *Backend) acquire(ctx context.Context) (*link, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, rpc.ErrClosed
	}
	if b.link != nil {
		select {
		case <-b.link.Done():
			_ = b.link.Close()
			b.link = nil
		default:
		}
	}
	if b.link == nil {
		l, err := b.connect(ctx)
		if err != nil {
			return nil, err
		}
		b.link = l
	}
	if b.timer != nil {
		b.timer.Stop()
	}
	b.calls++
	return b.link, nil
}

func (b *Backend) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls--
	b.watchIdle()
}

// watchIdle runs with mu held.
func (b *Backend) watchIdle() {
	if b.calls == 0 && !b.closed && b.link != nil && b.link.own {
		b.timer = time.AfterFunc(b.idle, b.endIdle)
	}
}

// endIdle ends the backend started here, unless something runs in it.
func (b *Backend) endIdle() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls > 0 || b.closed || b.link == nil || !b.link.own {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), connectFor)
	defer cancel()
	var activity struct {
		Active bool `json:"active"`
	}
	err := b.link.Call(ctx, "app.activity", nil, &activity)
	if err == nil && activity.Active {
		b.watchIdle()
		return
	}
	b.keepOperations(ctx)
	_ = b.link.Close()
	b.link = nil
}

const maxEarlier = 100

func (b *Backend) keepOperations(ctx context.Context) {
	for _, o := range []struct {
		method string
		to     *[]json.RawMessage
	}{{"transfer.list", &b.earlier.Transfers}, {"copy.list", &b.earlier.Copies}} {
		var list struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := b.link.Call(ctx, o.method, nil, &list); err != nil {
			b.log.Warn("cannot keep the finished operations", "method", o.method, "err", err)
			continue
		}
		all := append(append([]json.RawMessage(nil), *o.to...), list.Items...)
		*o.to = all[max(0, len(all)-maxEarlier):]
	}
}

// Close ends the connection, and a backend started here with everything it
// runs.
func (b *Backend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.timer != nil {
		b.timer.Stop()
	}
	if b.link == nil {
		return nil
	}
	err := b.link.Close()
	b.link = nil
	return err
}

func (b *Backend) connect(ctx context.Context) (*link, error) {
	ctx, cancel := context.WithTimeout(ctx, connectFor)
	defer cancel()
	for {
		if conn, err := agentsock.Dial(ctx, b.dir); err == nil {
			return b.greet(ctx, rpc.NewClient(conn, nil), false)
		}
		l, err := b.start(ctx)
		if !errors.Is(err, errAlreadyRunning) {
			return l, err
		}
		select {
		case <-time.After(connectEvery):
		case <-ctx.Done():
			return nil, errNoSocket
		}
	}
}

func (b *Backend) start(ctx context.Context) (*link, error) {
	// Cheaper than a process that would only find the directory taken.
	lock, err := config.LockDir(b.dir)
	if errors.Is(err, config.ErrLocked) {
		return nil, errAlreadyRunning
	}
	if err != nil {
		return nil, fmt.Errorf("lock the config directory: %w", err)
	}
	if err := lock.Release(); err != nil {
		return nil, fmt.Errorf("unlock the config directory: %w", err)
	}
	conn, err := startProcess(b.command())
	if err != nil {
		return nil, err
	}
	refused := make(chan struct{})
	var once sync.Once
	c := rpc.NewClient(conn, func(method string, _ json.RawMessage) {
		if method == "startupFailed" { // alreadyRunning is its only code
			once.Do(func() { close(refused) })
		}
	})
	l, err := b.greet(ctx, c, true)
	if err != nil {
		select {
		case <-refused:
			return nil, errAlreadyRunning
		default:
		}
	}
	return l, err
}

type helloParams struct {
	Client          string `json:"client"`
	ProtocolVersion int    `json:"protocolVersion"`
}

func (b *Backend) greet(ctx context.Context, c *rpc.Client, own bool) (*link, error) {
	err := c.Call(ctx, "hello",
		helloParams{Client: b.client, ProtocolVersion: rpc.ProtocolVersion}, nil)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("greet the backend: %w", err)
	}
	b.log.Info("connected to the backend", "started", own)
	return &link{Client: c, own: own}, nil
}

// process is a backend process as a stream; closing it ends the process
// (stdin EOF) and waits for its cleanup.
type process struct {
	io.WriteCloser

	out *os.File
	cmd *exec.Cmd
}

func (p *process) Read(b []byte) (int, error) { return p.out.Read(b) }

func startProcess(cmd *exec.Cmd) (*process, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start the backend: %w", err)
	}
	// Not StdoutPipe: Wait would close it under the reader.
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("start the backend: %w", err)
	}
	cmd.Stdout = w
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("start the backend: %w", err)
	}
	return &process{WriteCloser: stdin, out: r, cmd: cmd}, nil
}

func (p *process) Close() error {
	_ = p.WriteCloser.Close()
	kill := time.AfterFunc(stopFor, func() { _ = p.cmd.Process.Kill() })
	defer kill.Stop()
	defer p.out.Close()
	if err := p.cmd.Wait(); err != nil {
		return fmt.Errorf("the backend ended: %w", err)
	}
	return nil
}
