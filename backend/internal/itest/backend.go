//go:build integration || realprovider

package itest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
)

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// OctodBinary builds cmd/octod once per test binary and returns its path.
func OctodBinary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "octod-itest-")
		if err != nil {
			buildErr = err
			return
		}
		buildPath = filepath.Join(dir, "octod")
		cmd := exec.Command("go", "build", "-o", buildPath, "./cmd/octod")
		cmd.Dir = filepath.Join(RepoRoot(), "backend")
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build octod: %w\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildPath
}

// Backend is a running octod driven over real JSON-RPC stdin/stdout.
type Backend struct {
	t       testing.TB
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[string]chan rpc.Message
	notes   chan rpc.Message
	dropped atomic.Int64 // notifications nobody read in time
	stderr  *lockedBuffer
	exited  chan struct{}
	readEnd chan struct{} // closed when readLoop returns

	ConfigDir    string
	extraSecrets []string
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// StartBackend launches octod (debug API, in-memory keyring, temporary config
// dir) and performs the hello handshake. At test end it shuts the backend down
// and fails the test if any known secret appeared in its logs.
func StartBackend(t testing.TB, extraEnv ...string) *Backend {
	t.Helper()
	return StartBackendIn(t, t.TempDir(), extraEnv...)
}

// StartBackendIn is StartBackend with a given config dir (to restart a
// backend on the same state). The in-memory keyring does not survive a
// restart: callers re-create connections or pass a file keyring
// ("OCTOD_KEYRING=file:<path>" in extraEnv).
func StartBackendIn(t testing.TB, cfgDir string, extraEnv ...string) *Backend {
	t.Helper()
	return startBackend(t, cfgDir, nil, extraEnv)
}

// StartBackendWithAgents is StartBackendIn serving agents (octod mcp) too, as
// the application starts it.
func StartBackendWithAgents(t testing.TB, cfgDir string, extraEnv ...string) *Backend {
	t.Helper()
	return startBackend(t, cfgDir, []string{"-agent-socket"}, extraEnv)
}

func startBackend(t testing.TB, cfgDir string, args, extraEnv []string) *Backend {
	t.Helper()
	cmd := exec.Command(OctodBinary(t), append([]string{"-debug-api", "-log-level", "debug"}, args...)...)
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+cfgDir, "OCTOD_KEYRING=memory")
	cmd.Env = append(cmd.Env, extraEnv...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("octod StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("octod StdoutPipe: %v", err)
	}
	// notes is large because most tests never read notifications (progress,
	// job events); ones that wait for a notification drain it first.
	b := &Backend{
		t:         t,
		cmd:       cmd,
		stdin:     stdin,
		pending:   make(map[string]chan rpc.Message),
		notes:     make(chan rpc.Message, 4096),
		stderr:    &lockedBuffer{},
		exited:    make(chan struct{}),
		readEnd:   make(chan struct{}),
		ConfigDir: cfgDir,
	}
	cmd.Stderr = b.stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start octod: %v", err)
	}
	go b.readLoop(stdout)
	go func() { _ = cmd.Wait(); close(b.exited) }()
	// Cleanups run LIFO: Close first, then the log scan.
	t.Cleanup(func() { b.AssertNoSecretsLogged(t, b.secrets()...) })
	t.Cleanup(b.Close)

	var hello struct {
		Name            string `json:"name"`
		ProtocolVersion int    `json:"protocolVersion"`
	}
	params := map[string]any{"client": "itest", "protocolVersion": rpc.ProtocolVersion}
	if err := b.Call(Ctx(t), "hello", params, &hello); err != nil {
		t.Fatalf("hello: %v", err)
	}
	return b
}

// TrackSecret adds a value that must never show up in backend logs.
func (b *Backend) TrackSecret(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.extraSecrets = append(b.extraSecrets, s)
}

func (b *Backend) secrets() []string {
	e := envValues() // no reachability check: real-provider runs have no stand
	out := []string{e.Root.Secret}
	for _, u := range e.Users {
		out = append(out, u.Secret)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return append(out, b.extraSecrets...)
}

func (b *Backend) readLoop(r io.Reader) {
	defer close(b.readEnd)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m rpc.Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			b.t.Errorf("octod wrote non-JSON to stdout: %q", sc.Text())
			continue
		}
		if m.ID == nil {
			select {
			case b.notes <- m:
			default:
				b.dropped.Add(1)
			}
			continue
		}
		b.mu.Lock()
		ch := b.pending[string(m.ID)]
		delete(b.pending, string(m.ID))
		b.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		b.t.Errorf("read octod stdout: %v", err)
	}
}

// Call performs a request; out may be nil. Returns *rpc.Error for RPC errors.
func (b *Backend) Call(ctx context.Context, method string, params, out any) error {
	id := b.nextID.Add(1)
	key := fmt.Sprint(id)
	ch := make(chan rpc.Message, 1)
	b.mu.Lock()
	b.pending[key] = ch
	b.mu.Unlock()

	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	line, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", method, err)
	}
	if _, err := b.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write to octod: %w", err)
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		cancel, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]any{"id": id},
		})
		_, _ = b.stdin.Write(append(cancel, '\n'))
		return ctx.Err()
	case <-b.exited:
		return fmt.Errorf("octod exited; stderr:\n%s", b.stderr)
	}
}

func (b *Backend) Notifications() <-chan rpc.Message { return b.notes }

func (b *Backend) Stderr() string { return b.stderr.String() }

// Kill terminates the backend with SIGKILL (crash simulation).
func (b *Backend) Kill() {
	_ = b.cmd.Process.Kill()
	b.waitExit()
}

// waitExit waits for the process and for readLoop: it reports through b.t,
// which must not happen after the test has completed.
func (b *Backend) waitExit() {
	<-b.exited
	<-b.readEnd
	if n := b.dropped.Load(); n > 0 {
		b.t.Logf("%d notifications dropped: nobody read them", n)
	}
}

// Close shuts the backend down gracefully (stdin EOF) and kills it if needed.
func (b *Backend) Close() {
	_ = b.stdin.Close()
	select {
	case <-b.exited:
	case <-time.After(5 * time.Second):
		_ = b.cmd.Process.Kill()
	}
	b.waitExit()
}

func (b *Backend) AssertNoSecretsLogged(t testing.TB, secrets ...string) {
	t.Helper()
	logs := b.Stderr()
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			t.Fatalf("secret leaked into backend logs")
		}
	}
}
