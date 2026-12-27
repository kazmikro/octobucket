package mcp

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/rpc"
)

const helperEnv = "OCTO_MCP_TEST_BACKEND"

// TestMain also plays the backend process the tests start: it holds the
// config directory and is active while the file "active" is in it.
func TestMain(m *testing.M) {
	dir := os.Getenv(helperEnv)
	if dir == "" {
		os.Exit(m.Run())
	}
	lock, err := config.LockDir(dir)
	if err != nil {
		os.Exit(3)
	}
	srv := rpc.NewServer(os.Stdout)
	srv.Handle("hello", rpc.Typed(func(context.Context, helloParams) (rpc.Empty, error) { return rpc.Empty{}, nil }))
	srv.Handle("bucket.list", rpc.Typed(func(context.Context, params) (rpc.Empty, error) { return rpc.Empty{}, nil }))
	srv.Handle("app.activity", rpc.Typed(func(context.Context, rpc.Empty) (map[string]bool, error) {
		_, err := os.Stat(filepath.Join(dir, "active"))
		return map[string]bool{"active": err == nil}, nil
	}))
	list := rpc.Typed(func(context.Context, rpc.Empty) (map[string]any, error) {
		return map[string]any{"items": []any{map[string]string{"id": "1", "state": "done"}}}, nil
	})
	srv.Handle("transfer.list", list)
	srv.Handle("copy.list", list)
	_ = srv.Serve(context.Background(), os.Stdin)
	_ = lock.Release()
	os.Exit(0)
}

func testBackend(t *testing.T, started *atomic.Int32) (*Backend, string) {
	t.Helper()
	dir := t.TempDir()
	b := NewBackend(dir, "test", func() *exec.Cmd {
		started.Add(1)
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperEnv+"="+dir)
		return cmd
	}, slog.New(slog.DiscardHandler))
	b.idle = 50 * time.Millisecond
	t.Cleanup(func() { _ = b.Close() })
	return b, dir
}

func isFree(dir string) bool {
	l, err := config.LockDir(dir)
	if err != nil {
		return false
	}
	_ = l.Release()
	return true
}

func waitFree(t *testing.T, dir string) {
	t.Helper()
	for range 200 {
		if isFree(dir) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("an idle backend still holds the config directory")
}

func TestIdleBackendLeavesAndComesBack(t *testing.T) {
	var started atomic.Int32
	b, dir := testBackend(t, &started)
	ctx := context.Background()
	active := filepath.Join(dir, "active")
	if err := os.WriteFile(active, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Call(ctx, "bucket.list", params{}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * b.idle)
	if isFree(dir) {
		t.Fatal("a backend with something running was ended")
	}
	if err := os.Remove(active); err != nil {
		t.Fatal(err)
	}
	waitFree(t, dir)
	if got := b.Earlier(); len(got.Transfers) != 1 || len(got.Copies) != 1 {
		t.Errorf("Earlier() = %v, want the finished operations", got)
	}
	if err := b.Call(ctx, "bucket.list", params{}, nil); err != nil {
		t.Fatalf("call after the idle end: %v", err)
	}
	if got := started.Load(); got != 2 {
		t.Errorf("started %d backends, want 2", got)
	}
}

func TestCloseEndsTheBackend(t *testing.T) {
	var started atomic.Int32
	b, dir := testBackend(t, &started)
	if err := b.Call(context.Background(), "bucket.list", params{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Errorf("Close() = %v", err)
	}
	if !isFree(dir) {
		t.Error("the config directory is held after Close")
	}
	if err := b.Call(context.Background(), "bucket.list", params{}, nil); !errors.Is(err, rpc.ErrClosed) {
		t.Errorf("call after Close = %v, want ErrClosed", err)
	}
}

func TestOnlyMethodsForAgentsAreCalled(t *testing.T) {
	var started atomic.Int32
	b, _ := testBackend(t, &started)
	if err := b.Call(context.Background(), "key.import", nil, nil); err == nil || started.Load() > 0 {
		t.Errorf("key.import = %v, %d backends started", err, started.Load())
	}
}
